(function (root, factory) {
  const model = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = model;
  root.DoorbellAnswerState = model;
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  function controls(state, talkbackSupported) {
    const live = state === 'live';
    return { listenEnabled: live, talkEnabled: live && Boolean(talkbackSupported) };
  }

  function releasedConnection(state) {
    if (state === 'error') return { label: 'Live view unavailable', tone: 'error' };
    if (state === 'live') return { label: 'Connected', tone: 'ready' };
    return { label: 'Connecting', tone: 'pending' };
  }

  function answerResult(eventID, status, answer) {
    const at = answer?.answered_at;
    if (status === 200 && eventID && answer?.event_id === eventID &&
        typeof at === 'string' && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(at) &&
        at !== '0001-01-01T00:00:00Z' && Number.isFinite(Date.parse(at)) &&
        typeof answer.answered_by === 'string') {
      return { status: 'saved', label: answer.answered_by ? `Answered by ${answer.answered_by}` : 'Answered' };
    }
    if (status >= 400 && status < 500) return { status: 'rejected', label: 'Answer not saved' };
    return { status: 'unknown', label: 'Answer unconfirmed' };
  }

  function endedCopy(status) {
    if (status === 'pending') return 'Waiting for confirmation that the ring was marked answered.';
    if (status === 'saved') return 'The ring is marked answered. Its saved evidence remains in Vedetta.';
    if (status === 'rejected') return 'Vedetta could not mark the ring answered. Review the ring before dismissing it.';
    return 'Vedetta could not confirm whether the answer was saved. Check doorbell activity.';
  }

  function manualEndedCopy() {
    return 'The live session is closed. No doorbell ring or activity was created.';
  }

  function session(eventID) {
    const ring = Boolean(eventID);
    return {
      ring,
      title: ring ? 'Someone’s at the door' : 'Doorstep view',
      time: ring ? 'just now' : 'opened now',
      endedAction: ring ? 'Review doorbell activity' : 'Back to cameras',
      endedHref: ring ? '/doorbell.html' : '/',
    };
  }

  function shouldAcknowledge(camera, eventID) {
    return Boolean(camera && eventID);
  }

  function defaultListening() {
    return true;
  }

  function nextVideoStallAction(transport) {
    return transport === 'webrtc' ? 'hls' : 'error';
  }

  function listenPresentation(active, needsGesture, paused) {
    if (paused) return { label: 'Paused', audio: ' · audio paused while talking' };
    if (active) return { label: 'Listening', audio: ' · camera audio on' };
    if (needsGesture) return { label: 'Tap to hear', audio: ' · tap to enable camera audio' };
    return { label: 'Listen', audio: ' · camera audio off' };
  }

  function talkAudioTransition(listening, preferred = listening, needsGesture = false) {
    const pause = Boolean(listening);
    return { pause, restoreOnRelease: pause || Boolean(preferred && !needsGesture) };
  }

  function talkCopy(state, supported, codec, listening = true) {
    if (state === 'error') return { label: 'Talk unavailable', hint: 'Live view is unavailable' };
    if (!supported) return { label: 'Talk unavailable', hint: 'Camera has no audio return channel' };
    if (state !== 'live') return { label: 'Waiting for live view', hint: 'Microphone stays off' };
    const release = listening ? 'Release to listen' : 'Release when finished';
    return { label: 'Hold to talk', hint: codec ? `${release} · ${codec}` : release };
  }

  return {
    answerResult,
    controls,
    defaultListening,
    endedCopy,
    listenPresentation,
    manualEndedCopy,
    nextVideoStallAction,
    releasedConnection,
    session,
    shouldAcknowledge,
    talkAudioTransition,
    talkCopy,
  };
});
