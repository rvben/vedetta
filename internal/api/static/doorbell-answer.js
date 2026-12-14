(() => {
  'use strict';

  const params = new URLSearchParams(location.search);
  const camera = params.get('camera') || '';
  const eventID = params.get('event') || '';
  const session = window.DoorbellAnswerState.session(eventID);
  const root = document.getElementById('doorstep');
  const video = document.getElementById('doorstep-video');
  const snapshot = document.getElementById('doorstep-snapshot');
  const listen = document.getElementById('doorstep-listen');
  const listenLabel = document.getElementById('doorstep-listen-label');
  const talk = document.getElementById('doorstep-talk');
  const connection = document.getElementById('doorstep-connection');
  const connectionState = document.getElementById('doorstep-connection-state');
  const audioState = document.getElementById('doorstep-audio-state');
  const errorPanel = document.getElementById('doorstep-error');
  const connectingCopy = document.getElementById('doorstep-connecting-copy');
  const VIDEO_STALL_TIMEOUT_MS = 8000;
  const SIGNALING_TIMEOUT_MS = 15000;
  const ANSWER_WARNING_MS = 15000;
  // The live playlist handler can wait 16 seconds for a cold camera.
  const HLS_STARTUP_TIMEOUT_MS = 16000 + VIDEO_STALL_TIMEOUT_MS;
  let liveSession = null;
  let talkSetup = null;
  let talkPeer = null;
  let microphone = null;
  let talking = false;
  let ended = false;
  let liveState = 'connecting';
  let talkbackSupported = false;
  let talkbackCodec = '';
  let answer = { status: 'pending' };
  let listening = false;
  let listenPreference = true;
  let listenNeedsGesture = false;
  let listenPausedForTalk = false;
  let restoreListeningOnRelease = false;
  let listenAttempt = 0;
  const stateModel = window.DoorbellAnswerState;

  const displayName = (value) => value.split(/[_-]+/).filter(Boolean).map((part) => part[0].toUpperCase() + part.slice(1)).join(' ');
  const apiPath = (suffix) => `/api/cameras/${encodeURIComponent(camera)}${suffix}`;

  function csrfToken() {
    const match = document.cookie.split(';').map((part) => part.trim()).find((part) => part.startsWith('vedetta_csrf='));
    return match ? decodeURIComponent(match.slice('vedetta_csrf='.length)) : '';
  }

  function postJSON(url, body, signal) {
    const headers = { 'Content-Type': 'application/json' };
    const csrf = csrfToken();
    if (csrf) headers['X-CSRF-Token'] = csrf;
    return fetch(url, { method: 'POST', headers, signal, body: body === undefined ? undefined : JSON.stringify(body) });
  }

  function setConnection(label, tone = 'pending') {
    connectionState.textContent = label;
    connection.dataset.tone = tone;
  }

  function setTalkCopy(label, hint) {
    talk.querySelector('.doorstep-talk-label').textContent = label;
    talk.querySelector('.doorstep-talk-hint').textContent = hint;
  }

  function stopVideo() {
    liveSession?.controller.abort();
    liveSession = null;
    video.pause();
    video.srcObject = null;
    video.removeAttribute('src');
    video.load();
  }

  // Each transport owns its requests, peer and frame callbacks. A late
  // result from WebRTC cannot start another fallback or revive an ended call.
  function beginVideo(transport) {
    stopVideo();
    const controller = new AbortController();
    const { signal } = controller;
    function failed() {
      if (signal.aborted) return;
      if (liveState === 'live') showRecovering();
      if (stateModel.nextVideoStallAction(transport) === 'hls') {
        startHLSFallback();
        return;
      }
      showError(session.ring
        ? 'Live view unavailable. You can still review the saved ring image.'
        : 'Live view unavailable. The latest camera snapshot remains available.');
    }
    function watch(receiver) {
      const stop = watchVideoFrames(video, {
        receiver,
        timeout: VIDEO_STALL_TIMEOUT_MS,
        startupTimeout: transport === 'hls' ? HLS_STARTUP_TIMEOUT_MS : VIDEO_STALL_TIMEOUT_MS,
        onFirstFrame: markLive,
        onStartupTimeout: failed,
        onStall: failed,
      });
      signal.addEventListener('abort', stop, { once: true });
    }
    video.addEventListener('error', failed, { signal });
    liveSession = { controller, failed };
    return { signal, failed, watch };
  }

  function showRecovering() {
    closeTalkbackSession();
    liveState = 'recovering';
    root.dataset.state = 'recovering';
    document.getElementById('doorstep-live-label').textContent = 'RECONNECTING';
    connectingCopy.textContent = 'Video stopped updating. Reconnecting…';
    setConnection('Video stalled · reconnecting', 'warning');
    syncAudioControls();
  }

  function syncReadyTalkCopy() {
    if (!talkbackSupported || talking) return;
    const copy = stateModel.talkCopy(liveState, true, talkbackCodec, listening);
    setTalkCopy(copy.label, copy.hint);
  }

  function renderListening() {
    const active = listening && liveState === 'live' && !listenPausedForTalk;
    const presentation = stateModel.listenPresentation(active, listenNeedsGesture, listenPausedForTalk);
    const canListen = liveState === 'live' && !talking && !ended;
    listen.disabled = !canListen;
    listen.classList.toggle('is-active', active);
    listen.classList.toggle('needs-gesture', listenNeedsGesture && canListen);
    listen.setAttribute('aria-pressed', String(active));
    listen.querySelector('.speaker-on').hidden = !active;
    listen.querySelector('.speaker-off').hidden = active;
    listenLabel.textContent = presentation.label;
    audioState.textContent = presentation.audio;
    syncReadyTalkCopy();
  }

  function silenceIncomingAudio(clearPrompt = true) {
    listenAttempt++;
    video.muted = true;
    listening = false;
    if (clearPrompt) listenNeedsGesture = false;
    renderListening();
  }

  function enableListening() {
    if (liveState !== 'live' || ended || talking) return Promise.resolve(false);
    const attempt = ++listenAttempt;
    const wasPlaying = !video.paused;
    video.muted = false;
    let playback;
    try {
      playback = video.play();
    } catch (_) {
      playback = Promise.reject(new Error('audio playback blocked'));
    }
    return Promise.resolve(playback).then(() => {
      if (attempt !== listenAttempt || liveState !== 'live' || ended || talking) return false;
      listening = true;
      listenNeedsGesture = false;
      renderListening();
      return true;
    }).catch(() => {
      if (attempt !== listenAttempt) return false;
      video.muted = true;
      listening = false;
      listenNeedsGesture = true;
      // Autoplay policy can pause the picture when unmuting is denied.
      if (wasPlaying && video.paused) {
        const owner = liveSession;
        video.play().catch(() => {
          if (attempt === listenAttempt) owner.failed();
        });
      }
      renderListening();
      return false;
    });
  }

  function pauseListeningForTalk() {
    const transition = stateModel.talkAudioTransition(listening, listenPreference, listenNeedsGesture);
    restoreListeningOnRelease = transition.restoreOnRelease;
    listenPausedForTalk = transition.pause;
    listenAttempt++;
    video.muted = true;
    listening = false;
    if (transition.pause) listenNeedsGesture = false;
    renderListening();
  }

  function resumeListeningAfterTalk() {
    const restore = restoreListeningOnRelease && listenPreference && liveState === 'live' && !ended;
    restoreListeningOnRelease = false;
    listenPausedForTalk = false;
    renderListening();
    if (restore) enableListening();
  }

  function syncAudioControls() {
    const controls = stateModel.controls(liveState, talkbackSupported);
    talk.disabled = !controls.talkEnabled;
    if (!controls.listenEnabled) {
      silenceIncomingAudio();
      listenPausedForTalk = false;
      restoreListeningOnRelease = false;
    }
    renderListening();
  }

  function closeTalkbackSession() {
    talkSetup?.abort();
    talkSetup = null;
    talking = false;
    if (microphone) microphone.getAudioTracks().forEach((track) => { track.enabled = false; });
    if (talkPeer) talkPeer.close();
    if (microphone) microphone.getTracks().forEach((track) => track.stop());
    talkPeer = null;
    microphone = null;
    talk.classList.remove('is-talking');
    talk.setAttribute('aria-pressed', 'false');
  }

  function showRingSnapshot() {
    if (ended && answer.status === 'saved' && snapshot.complete &&
        snapshot.naturalWidth && !snapshot.dataset.fallback) {
      snapshot.alt = 'Ring snapshot';
      document.getElementById('ring-receipt').prepend(snapshot);
    }
  }

  function renderAnswer() {
    if (!session.ring) return;
    const saved = answer.status === 'saved';
    if (ended) {
      document.getElementById('doorstep-ended-copy').textContent = stateModel.endedCopy(answer.status);
      if (saved) {
        const receipt = document.getElementById('ring-receipt');
        receipt.textContent = name + ' · ' + answer.label;
        showRingSnapshot();
        receipt.hidden = false;
      }
      return;
    }
    const chip = document.getElementById('doorstep-answered');
    chip.classList.toggle('is-warning', !saved);
    chip.querySelector('.doorstep-answer-success').toggleAttribute('hidden', !saved);
    chip.querySelector('.doorstep-answer-warning').toggleAttribute('hidden', saved);
    document.getElementById('doorstep-answered-copy').textContent = answer.label;
    chip.hidden = false;
  }

  function showError(message) {
    closeTalkbackSession();
    stopVideo();
    liveState = 'error';
    errorPanel.hidden = false;
    document.getElementById('doorstep-error-copy').textContent = message;
    root.dataset.state = 'error';
    document.getElementById('doorstep-live-label').textContent = 'SNAPSHOT';
    setConnection('Live view unavailable', 'error');
	setTalkCopy('Talk unavailable', 'Live view is unavailable');
	syncAudioControls();
  }

  async function acknowledge() {
    if (!stateModel.shouldAcknowledge(camera, eventID)) {
      answer = { status: 'rejected' };
      return;
    }
    // The request can still confirm after the warning or after End.
    const warning = setTimeout(() => {
      answer = stateModel.answerResult(eventID);
      renderAnswer();
    }, ANSWER_WARNING_MS);
    try {
      const response = await postJSON(apiPath(`/doorbell/${encodeURIComponent(eventID)}/answer`));
      const body = response.ok ? await response.json() : null;
      answer = stateModel.answerResult(eventID, response.status, body);
    } catch (_) {
      // The write can succeed even when the response never reaches us.
      answer = stateModel.answerResult(eventID);
    } finally {
      clearTimeout(warning);
    }
    renderAnswer();
  }

  async function iceServers(signal) {
	try {
	  const response = await fetch('/api/streaming/ice-servers', { signal });
	  if (!response.ok) return [];
	  const body = await response.json();
	  return body.ice_servers || [];
	} catch (_) {
	  return [];
	}
  }

  async function startLive() {
    if (ended) return;
    if (!camera) {
      showError('Choose a doorbell camera from Cameras to open this view.');
      return;
    }
    const { signal, failed, watch } = beginVideo('webrtc');
    errorPanel.hidden = true;
    liveState = 'connecting';
    root.dataset.state = 'connecting';
    document.getElementById('doorstep-live-label').textContent = 'CONNECTING';
    connectingCopy.textContent = 'Opening secure live view…';
    setConnection('Connecting');
    syncAudioControls();
    const deadline = setTimeout(failed, SIGNALING_TIMEOUT_MS);
    signal.addEventListener('abort', () => clearTimeout(deadline), { once: true });
    try {
      const servers = await iceServers(signal);
      if (signal.aborted) return;
      const peer = new RTCPeerConnection({ iceServers: servers });
      signal.addEventListener('abort', () => peer.close(), { once: true });
      const { receiver } = peer.addTransceiver('video', { direction: 'recvonly' });
      peer.addTransceiver('audio', { direction: 'recvonly' });
      // Audio and video may arrive in separate streams. Keep one player
      // attachment so the second track cannot replace the first.
      const stream = new MediaStream();
      peer.ontrack = ({ track }) => {
        if (signal.aborted) return;
        stream.addTrack(track);
        if (!video.srcObject) video.srcObject = stream;
        if (track.kind === 'video') video.play().catch(failed);
      };
      peer.oniceconnectionstatechange = () => {
        if (['failed', 'disconnected'].includes(peer.iceConnectionState)) failed();
      };
      await peer.setLocalDescription(await peer.createOffer());
      await waitForICE(peer);
      if (signal.aborted) return;
      const response = await postJSON(apiPath('/webrtc/offer?quality=low'), peer.localDescription, signal);
      if (!response.ok) throw new Error('WebRTC negotiation failed');
      const answer = await response.json();
      if (signal.aborted) return;
      clearTimeout(deadline);
      watch(receiver);
      await peer.setRemoteDescription(answer);
    } catch (_) {
      failed();
    }
  }

  function waitForICE(peer) {
    if (peer.iceGatheringState === 'complete') return Promise.resolve();
    return new Promise((resolve) => {
      const timeout = setTimeout(resolve, 2500);
      peer.addEventListener('icegatheringstatechange', () => {
        if (peer.iceGatheringState === 'complete') { clearTimeout(timeout); resolve(); }
      });
    });
  }

  async function startHLSFallback() {
    const { signal, failed, watch } = beginVideo('hls');
    watch();
    const url = apiPath('/live.m3u8?quality=low');
    try {
      if (video.canPlayType('application/vnd.apple.mpegurl')) {
        video.src = url;
        await video.play();
        return;
      }

      // Load the bundled player only when WebRTC and native HLS cannot
      // serve this call. End or retry can happen during the download.
      await import('/lib/hls.min.js');
      if (signal.aborted) return;
      if (!Hls.isSupported()) return failed();
      const player = new Hls({ lowLatencyMode: true, backBufferLength: 10 });
      signal.addEventListener('abort', () => player.destroy(), { once: true });
      player.on(Hls.Events.MANIFEST_PARSED, () => {
        if (!signal.aborted) video.play().catch(failed);
      });
      player.on(Hls.Events.ERROR, (_, data) => {
        if (data.fatal) failed();
      });
      player.loadSource(url);
      player.attachMedia(video);
    } catch (_) {
      failed();
    }
  }

  function markLive() {
    liveState = 'live';
    root.dataset.state = 'live';
    document.getElementById('doorstep-live-label').textContent = 'LIVE';
    setConnection('Connected', 'ready');
    syncAudioControls();
    if (listenPreference) enableListening();
  }

  async function loadTalkbackCapability() {
    try {
      const response = await fetch(apiPath('/talkback/capabilities'));
      const body = await response.json();
      if (!response.ok || !body.supported) {
		talkbackSupported = false;
        talkbackCodec = '';
        setTalkCopy('Talk unavailable', body.reason || 'Camera has no audio return channel');
		syncAudioControls();
        return;
	  }
	  talkbackSupported = true;
	  talkbackCodec = body.codec || '';
	  const copy = stateModel.talkCopy(liveState, true, talkbackCodec, listening);
	  setTalkCopy(copy.label, copy.hint);
	  syncAudioControls();
    } catch (_) {
	  talkbackSupported = false;
      setTalkCopy('Talk unavailable', 'Could not check camera audio');
	  syncAudioControls();
    }
  }

  async function ensureTalkPeer(signal) {
    if (talkPeer && microphone) return;
    setTalkCopy('Connecting microphone…', 'Keep holding to speak');
    const stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false });
    // Permission prompts can outlive a press, a recovery or the entire call.
    if (signal.aborted) {
      stream.getTracks().forEach(track => track.stop());
      return;
    }
    microphone = stream;
    const track = stream.getAudioTracks()[0];
    track.enabled = false;
    const servers = await iceServers(signal);
    if (signal.aborted) return;
    const peer = new RTCPeerConnection({ iceServers: servers });
    talkPeer = peer;
    peer.addTrack(track, stream);
    await peer.setLocalDescription(await peer.createOffer());
    await waitForICE(peer);
    if (signal.aborted) return;
    const response = await postJSON(apiPath('/talkback/offer'), peer.localDescription, signal);
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      throw new Error(body.error || 'Talkback could not connect');
    }
    await peer.setRemoteDescription(await response.json());
  }

  async function startTalking(event) {
    if (talk.disabled || talking || ended) return;
    talking = true;
    pauseListeningForTalk();
    if (event.type === 'pointerdown') talk.setPointerCapture(event.pointerId);
    talkSetup = new AbortController();
    const { signal } = talkSetup;
    try {
      await ensureTalkPeer(signal);
      if (signal.aborted) return;
      talkSetup = null;
      microphone.getAudioTracks()[0].enabled = true;
      talk.classList.add('is-talking');
      talk.setAttribute('aria-pressed', 'true');
      setTalkCopy('Talking…', 'Release when finished');
      setConnection(`Talking to ${displayName(camera)}`, 'ready');
    } catch (error) {
      if (signal.aborted) return;
      closeTalkbackSession();
      talkbackSupported = false;
      talkbackCodec = '';
      setTalkCopy('Talk unavailable', error.message);
      resumeListeningAfterTalk();
      syncAudioControls();
      const released = stateModel.releasedConnection(liveState);
      setConnection(released.label, released.tone);
    }
  }

  function stopTalking() {
    if (talkSetup) closeTalkbackSession();
    talking = false;
    if (microphone) microphone.getAudioTracks().forEach((track) => { track.enabled = false; });
    talk.classList.remove('is-talking');
    talk.setAttribute('aria-pressed', 'false');
    resumeListeningAfterTalk();
    if (!ended) {
      const released = stateModel.releasedConnection(liveState);
      setConnection(released.label, released.tone);
    }
  }

  function stopAll() {
    ended = true;
    stopVideo();
    closeTalkbackSession();
    liveState = 'ended';
    root.dataset.state = 'ended';
    syncAudioControls();
    root.querySelector('.doorstep-camera').inert = true;
    root.querySelector('.doorstep-dock').inert = true;
    if (session.ring) {
      document.getElementById('return-wall').hidden = false;
      renderAnswer();
    } else {
      document.getElementById('doorstep-ended-copy').textContent = stateModel.manualEndedCopy();
    }
    document.getElementById('doorstep-ended').hidden = false;
    endedAction.focus();
  }

  listen.addEventListener('click', () => {
    if (listening) {
      listenPreference = false;
      silenceIncomingAudio();
      return;
    }
    listenPreference = true;
    enableListening();
  });
  talk.addEventListener('pointerdown', startTalking);
  talk.addEventListener('pointerup', stopTalking);
  talk.addEventListener('pointercancel', stopTalking);
  talk.addEventListener('lostpointercapture', stopTalking);
  talk.addEventListener('keydown', (event) => { if ((event.key === ' ' || event.key === 'Enter') && !event.repeat) startTalking(event); });
  talk.addEventListener('keyup', (event) => { if (event.key === ' ' || event.key === 'Enter') stopTalking(); });
	window.addEventListener('blur', stopTalking);
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) stopTalking();
  });
  document.getElementById('doorstep-end').addEventListener('click', stopAll);
  document.getElementById('doorstep-retry').addEventListener('click', startLive);
  window.addEventListener('pagehide', () => { if (!ended) stopAll(); });

  const name = displayName(camera || 'front_door');
  listenPreference = stateModel.defaultListening();
  document.title = `${session.ring ? 'Answer' : 'Open'} ${name} - Vedetta`;
  document.getElementById('doorstep-camera-name').textContent = name;
  document.getElementById('doorstep-camera-meta').textContent = name;
  document.getElementById('doorstep-title').textContent = session.title;
  document.getElementById('doorstep-time').textContent = session.time;
  document.getElementById('doorstep-manual').hidden = session.ring;
  const endedAction = document.getElementById('doorstep-ended-action');
  endedAction.textContent = session.endedAction;
  endedAction.href = session.endedHref;
  snapshot.addEventListener('error', () => {
    if (snapshot.dataset.fallback !== 'camera' && camera) {
      snapshot.dataset.fallback = 'camera';
      snapshot.src = apiPath(`/snapshot?t=${Date.now()}`);
      return;
    }
    if (snapshot.dataset.fallback !== 'icon') {
      snapshot.dataset.fallback = 'icon';
      snapshot.src = '/icon-512.png';
    }
  });
  if (eventID) {
    snapshot.addEventListener('load', showRingSnapshot);
    snapshot.src = `/api/events/${encodeURIComponent(eventID)}/snapshot`;
  } else if (camera) {
    snapshot.dataset.fallback = 'camera';
    snapshot.src = apiPath(`/snapshot?t=${Date.now()}`);
  }
  acknowledge();
  startLive();
  loadTalkbackCapability();
})();
