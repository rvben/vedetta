'use strict';

// Audio and the media clock can advance while the picture is frozen. Keep
// one deadline per connection and move it only on a frame or viewer resume.
function watchVideoFrames(video, {
  onFirstFrame, onStall, onStartupTimeout, receiver, timeout,
  startupTimeout = timeout, isPaused = () => false,
}) {
  var stopped = false;
  var hasFrame = false;
  var lastFrameAt = performance.now();
  var frameID = null;
  const checkPresented = receiver && video.requestVideoFrameCallback && video.getVideoPlaybackQuality;
  var presentedAtLastUpdate = checkPresented ? presentedCount() : null;
  // Callers with their own signaling deadline can omit the startup timer.
  var timer = onStartupTimeout ? setTimeout(check, startupTimeout) : null;

  function resetDeadline() {
    lastFrameAt = performance.now();
  }

  function check() {
    if (stopped) return;
    const hadFrame = hasFrame;
    if (document.hidden || isPaused() ||
        (hasFrame && video.paused && !video.error && !video.ended && video.readyState >= 2)) {
      resetDeadline();
    } else if (checkPresented) {
      checkProgress();
    } else if (!video.requestVideoFrameCallback && !receiver) {
      // WebKit can deliver timeupdate sparsely. Sample the element once
      // more before declaring a stall, without waiting on WebRTC stats.
      sampleElement();
    }
    // The first picture starts its own stall timer.
    if (!hadFrame && hasFrame) return;
    var remaining = (hasFrame ? timeout : startupTimeout) - (performance.now() - lastFrameAt);
    if (remaining > 0) timer = setTimeout(check, remaining);
    else if (hasFrame) onStall();
    else onStartupTimeout();
  }

  function frame() {
    if (stopped) return;
    if (checkPresented) presentedAtLastUpdate = presentedCount();
    observedPicture();
    if (video.requestVideoFrameCallback) frameID = video.requestVideoFrameCallback(frame);
  }

  function observedPicture() {
    resetDeadline();
    if (!hasFrame) {
      hasFrame = true;
      clearTimeout(timer);
      timer = setTimeout(check, timeout);
      onFirstFrame();
    }
  }

  var lastFrameCount = 0;
  function presentedCount() {
    const q = video.getVideoPlaybackQuality();
    return q && Number.isFinite(q.totalVideoFrames) && Number.isFinite(q.droppedVideoFrames)
      ? q.totalVideoFrames - q.droppedVideoFrames : null;
  }

  // WebKit can delay even the first callback. Require a rise since attachment
  // so a previous stream's pictures cannot make a new connection look live.
  function checkProgress() {
    if (stopped || video.readyState < 2 || video.paused || video.ended || video.error ||
        !video.videoWidth || !video.videoHeight) return;
    const count = presentedCount();
    if (presentedAtLastUpdate !== null && count !== null && count > presentedAtLastUpdate) observedPicture();
    presentedAtLastUpdate = count;
  }

  function countFrame(count) {
    if (!Number.isFinite(count) || count <= lastFrameCount) return;
    lastFrameCount = count;
    frame();
  }

  async function legacyFrame() {
    // MediaStream playback can leave getVideoPlaybackQuality() at zero.
    // Only the video receiver counts decoded pictures independently of audio.
    if (receiver && receiver.getStats) {
      if (video.readyState < 2 || !video.videoWidth || !video.videoHeight) return;
      try {
        const stats = await receiver.getStats();
        for (const report of stats.values()) {
          if (report.type === 'inbound-rtp' && Number.isFinite(report.framesDecoded)) {
            countFrame(report.framesDecoded);
            return;
          }
        }
      } catch {
        // A peer can close while the browser is collecting statistics.
        if (stopped) return;
      }
    }
    sampleElement();
  }

  var lastMediaTime = null;
  function sampleElement() {
    if (video.readyState < 2 || !video.videoWidth || !video.videoHeight) return;
    if (video.getVideoPlaybackQuality) {
      countFrame(presentedCount());
      return;
    }
    // Only browsers without frame telemetry need the media clock. A
    // repeated timeupdate at the same position is not progress.
    if (Number.isFinite(video.currentTime) && (lastMediaTime === null || Math.abs(video.currentTime - lastMediaTime) > 0.05)) {
      lastMediaTime = video.currentTime;
      frame();
    }
  }

  function resumeWatch(event) {
    // The first play request is part of startup, not a viewer resume.
    if (event.type === 'play' && !hasFrame) return;
    if (checkPresented) presentedAtLastUpdate = presentedCount();
    // Movement before the pause cannot prove the picture advanced after it.
    if (lastMediaTime !== null && Number.isFinite(video.currentTime)) {
      lastMediaTime = video.currentTime;
    }
    resetDeadline();
  }

  if (video.requestVideoFrameCallback) frameID = video.requestVideoFrameCallback(frame);
  else {
    video.addEventListener('loadeddata', legacyFrame);
    video.addEventListener('playing', legacyFrame);
    video.addEventListener('timeupdate', legacyFrame);
  }
  if (checkPresented) video.addEventListener('timeupdate', checkProgress);
  document.addEventListener('visibilitychange', resumeWatch);
  video.addEventListener('play', resumeWatch);
  return function() {
    stopped = true;
    clearTimeout(timer);
    if (frameID !== null) video.cancelVideoFrameCallback(frameID);
    video.removeEventListener('loadeddata', legacyFrame);
    video.removeEventListener('playing', legacyFrame);
    video.removeEventListener('timeupdate', legacyFrame);
    video.removeEventListener('timeupdate', checkProgress);
    document.removeEventListener('visibilitychange', resumeWatch);
    video.removeEventListener('play', resumeWatch);
  };
}
