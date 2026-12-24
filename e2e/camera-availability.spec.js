const { test, expect } = require('@playwright/test');
const { answerWebRTC } = require('./support/webrtc.cjs');

// A second page load would otherwise fetch through the worker, past the mocks.
test.use({ serviceWorkers: 'block' });

async function mockCameraPage(page, initialStatus) {
  let status = { name: 'test', ...initialStatus };
  const liveRequests = [];
  let statusRequestCount = 0;

  page.on('request', request => {
    const url = request.url();
    if (/live\.m3u8|\/mse(?:\/|\?|$)|\/webrtc(?:\/|\?|$)|\/mjpeg(?:\/|\?|$)/.test(url)) {
      liveRequests.push(url);
    }
  });

  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/cameras/test') {
      statusRequestCount++;
      return route.fulfill({ json: status });
    }
    if (path.endsWith('/timeline')) {
      return route.fulfill({ json: { segments: [], activity: [], events: [] } });
    }
    if (path.endsWith('/zones')) return route.fulfill({ json: { zones: [] } });
    if (path.endsWith('/snapshot')) {
      return route.fulfill({ status: 503, json: { error: 'no frame available' } });
    }
    return route.fulfill({ json: {} });
  });

  await page.route('**/partials/**', route => route.fulfill({
    contentType: 'text/html',
    body: '',
  }));

  return {
    liveRequests,
    setStatus(next) { status = { ...status, ...next }; },
    statusRequestCount() { return statusRequestCount; },
  };
}

test('sleeping camera is explained immediately without starting live video', async ({ page }) => {
  const mocked = await mockCameraPage(page, {
    online: false,
    sleeping: true,
    last_seen: new Date(Date.now() - 42 * 60 * 1000).toISOString(),
  });

  await page.goto('/camera?name=test');

  await expect(page.getByRole('status').filter({ hasText: 'Camera is sleeping' })).toBeVisible();
  await expect(page.getByText('This battery camera wakes when it detects motion.')).toBeVisible();
  const recordings = page.getByRole('link', { name: 'View recordings' });
  const checkAgain = page.getByRole('button', { name: 'Check again' });
  await expect(recordings).toHaveClass(/live-state-action-primary/);
  await expect(checkAgain).toBeVisible();
  for (const action of [recordings, checkAgain]) {
    const box = await action.boundingBox();
    expect(box).not.toBeNull();
    expect(box.height).toBeGreaterThanOrEqual(44);
  }
  await expect(page.locator('#stream-connecting')).toBeHidden();
  expect(mocked.liveRequests).toEqual([]);
});

test('offline camera is actionable, preserves history, and recovers when online', async ({ page }) => {
  const mocked = await mockCameraPage(page, {
    online: false,
    sleeping: false,
    last_seen: '2026-08-08T21:10:23Z',
    stream_error: 'RTSP source is unreachable',
  });

  await page.goto('/camera?name=test');

  await expect(page.getByRole('status').filter({ hasText: 'Camera offline' })).toBeVisible();
  await expect(page.getByText('Vedetta can’t reach this camera.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Try again' })).toHaveClass(/live-state-action-primary/);
  await expect(page.getByRole('link', { name: 'View recordings' })).toHaveAttribute('href', '/recordings');
  await page.getByText('Connection details', { exact: true }).click();
  await expect(page.getByText('RTSP source is unreachable')).toBeVisible();
  expect(mocked.liveRequests).toEqual([]);

  // Keep this focused on the availability transition rather than exercising a
  // real media stack: the transport suites cover MSE/HLS separately.
  await page.evaluate(() => {
    window.__availabilityStartedLive = 0;
    window.prewarmLiveHLS = () => {};
    window.startLiveStream = () => { window.__availabilityStartedLive += 1; };
  });

  // Simulate the periodic status poll being in flight when the user retries.
  // The manual action must supersede that slower background request.
  await page.evaluate(() => {
    const applicationFetch = window.fetch;
    window.__blockNextAvailability = true;
    window.fetch = (input, init) => {
      if (window.__blockNextAvailability && String(input).includes('/api/cameras/test')) {
        window.__blockNextAvailability = false;
        return new Promise(() => {});
      }
      return applicationFetch(input, init);
    };
    window.checkCameraAvailability(false);
  });
  await expect.poll(() => page.evaluate(() => window.__blockNextAvailability)).toBe(false);
  // The page polls on its own as well, so a slow start has already counted some.
  const before = mocked.statusRequestCount();
  mocked.setStatus({ online: true, sleeping: false, stream_error: '' });
  await page.getByRole('button', { name: 'Try again' }).click();

  await expect.poll(() => mocked.statusRequestCount()).toBe(before + 1);
  await expect(page.locator('#live-offline')).toBeHidden();
  await expect.poll(() => page.evaluate(() => window.__availabilityStartedLive)).toBe(1);
});

test('status API failure is not blamed on the camera', async ({ page }) => {
  await page.route('**/api/**', route => route.fulfill({ json: {} }));
  await page.route('**/api/cameras/test', route => route.fulfill({
    status: 503,
    json: { error: 'status unavailable' },
  }));
  await page.route('**/partials/**', route => route.fulfill({
    contentType: 'text/html',
    body: '',
  }));

  await page.goto('/camera?name=test');

  await expect(page.getByRole('status').filter({ hasText: 'Status unavailable' })).toBeVisible();
  await expect(page.getByText('Vedetta couldn’t check this camera.')).toBeVisible();
  await expect(page.getByText('Camera offline')).toHaveCount(0);
});

test('MSE waits for a picture before claiming live video', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Requires the MSE live path');
  await page.clock.install();
  const mocked = await mockCameraPage(page, { online: true, sleeping: false });
  await page.routeWebSocket('**/api/cameras/test/mse/ws', socket => {
    socket.send('video/mp4; codecs="avc1.64000c"');
  });
  await page.goto('/camera?name=test');
  await expect(page.locator('#live-video')).toHaveAttribute('src', /^blob:/);
  await expect(page.locator('#vc-time')).toHaveText('Loading…', { timeout: 1000 });
  await expect(page.locator('#btn-go-live')).not.toHaveClass(/is-live/);
  await expect(page.locator('#stream-connecting')).toBeVisible();
  await page.clock.fastForward(7000);
  await expect.poll(() => mocked.liveRequests.some(url => url.endsWith('/webrtc/offer'))).toBe(true);
});

for (const stage of ['handshake', 'status check']) {
  test('opening a recording cancels a pending MSE ' + stage, async ({ page, browserName }) => {
    test.skip(browserName !== 'chromium', 'Requires the MSE live path');
    await page.clock.install();
    await mockCameraPage(page, { online: true, sleeping: false });
    // Keep playback loading so a failed playlist cannot return us to live.
    await page.route('**/playback.m3u8?*', () => {});
    let connections = 0;
    let closed = false;
    await page.routeWebSocket('**/api/cameras/test/mse/ws', ws => {
      connections++;
      ws.onClose(() => { closed = true; });
    });
    await page.goto('/camera?name=test');
    await expect.poll(() => connections).toBe(1);

    let status;
    if (stage === 'status check') {
      await page.route('**/api/cameras/test', route => { status = route; });
      await page.clock.fastForward(11000);
      await expect.poll(() => !!status).toBe(true);
    }
    await page.evaluate(() => window.startPlayback(new Date()));
    await expect.poll(() => closed, { timeout: 1500 }).toBe(true);
    if (status) {
      const received = page.waitForResponse('**/api/cameras/test');
      await status.fulfill({ json: { online: true, sleeping: false } });
      await (await received).finished();
      await page.clock.runFor(1500);
    }
    await expect(page.locator('#playback-badge')).toBeVisible();
    await expect(page.locator('#live-reconnecting')).toBeHidden();
    expect(connections).toBe(1);
  });
}

test('a fragment arriving before updateend cannot overtake the queued keyframe', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Requires the MSE live path');
  await mockCameraPage(page, { online: true, sleeping: false });
  await page.addInitScript(() => {
    // The browser clears updating before dispatching updateend. Let the test
    // deliver a WebSocket message in that interval.
    MediaSource.prototype.addSourceBuffer = () => {
      const buffer = new EventTarget();
      buffer.buffered = { length: 0 };
      buffer.appendBuffer = bytes => {
        buffer.updating = true;
        window.appended.push(bytes[0]);
      };
      window.appended = [];
      window.testBuffer = buffer;
      return buffer;
    };
  });
  await page.routeWebSocket('**/api/cameras/test/mse/ws', ws => {
    ws.send('video/mp4; codecs="avc1.64000c"');
  });
  await page.goto('/camera?name=test');
  await page.waitForFunction(() => window.testBuffer);
  const order = await page.evaluate(() => {
    function receive(id) {
      mseWebSocket.dispatchEvent(new MessageEvent('message', { data: Uint8Array.of(id).buffer }));
    }
    receive(1);
    // Fill the queue while the first append is still in progress.
    for (let id = 2; id <= 121; id++) receive(id);
    window.testBuffer.updating = false;
    receive(122);
    for (let i = 0; i < 121; i++) {
      window.testBuffer.updating = false;
      window.testBuffer.dispatchEvent(new Event('updateend'));
    }
    return window.appended;
  });
  expect(order).toEqual(Array.from({ length: 122 }, (_, i) => i + 1));
});

test('a stalled WebRTC offer falls back to live HLS', async ({ page }) => {
  await page.clock.install();
  const camera = await mockCameraPage(page, { online: true, sleeping: false, cry: { enabled: true } });
  await page.route('**/api/cameras/test/webrtc/offer', () => {});
  await page.route('**/api/cameras/test/live.m3u8', () => {});
  await page.goto('/camera?name=test');
  await expect.poll(() => camera.liveRequests.some(url => url.endsWith('/webrtc/offer'))).toBe(true);
  await page.clock.fastForward(6000);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
  await page.clock.fastForward(10000);
  await expect.poll(() => camera.liveRequests.some(url => url.endsWith('/live.m3u8')), { timeout: 1500 }).toBe(true);
});

test('a WebRTC answer without a picture keeps the player connecting', async ({ page }) => {
  await mockCameraPage(page, { online: true, sleeping: false, cry: { enabled: true } });
  await page.route('**/api/cameras/test/webrtc/offer', async route => {
    // Answer the real browser offer locally, without sending any media.
    const answer = await page.evaluate(async offer => {
      const peer = new RTCPeerConnection();
      try {
        await peer.setRemoteDescription(offer);
        return await peer.createAnswer();
      } finally {
        peer.close();
      }
    }, route.request().postDataJSON());
    await route.fulfill({ json: answer });
  });
  await page.goto('/camera?name=test');
  await expect(page.locator('#stream-badge')).toContainText('WEBRTC');
  await expect(page.locator('#stream-connecting')).toBeVisible();
  await expect(page.locator('#vc-time')).toHaveText('Loading…', { timeout: 1000 });
  await expect(page.locator('#btn-go-live')).not.toHaveClass(/is-live/);
});

test('returning to live retries a stalled WebRTC configuration lookup', async ({ page }) => {
  await page.clock.install();
  await mockCameraPage(page, { online: true, sleeping: false, cry: { enabled: true } });
  let lookups = 0;
  let offers = 0;
  await page.route('**/api/streaming/ice-servers', route => {
    if (++lookups === 1) return;
    return route.fulfill({ json: { ice_servers: [] } });
  });
  await page.route('**/api/cameras/test/webrtc/offer', () => { offers++; });
  await page.route('**/api/cameras/test/live.m3u8', () => {});
  await page.route('**/playback.m3u8?*', () => {});
  await page.goto('/camera?name=test');
  await expect(page.locator('#stream-connecting')).toBeVisible();
  await expect.poll(() => lookups).toBe(1);
  await page.clock.fastForward(6000);
  await expect.poll(() => offers).toBe(1);
  await page.evaluate(() => window.startPlayback(new Date()));
  await expect(page.locator('#playback-badge')).toBeVisible();
  await page.keyboard.press('l');
  await expect.poll(() => lookups, { timeout: 2000 }).toBe(2);
  await expect.poll(() => offers).toBe(2);
});

async function serveWebRTC(page, { audio = false, preferWebRTC = true } = {}) {
  const status = { online: true, sleeping: false };
  if (preferWebRTC) status.cry = { enabled: true };
  const camera = await mockCameraPage(page, status);
  await answerWebRTC(page, '**/api/cameras/test/webrtc/offer', { audio });
  return camera;
}

// Linux WebKit sometimes stops presenting WebRTC pictures while it keeps
// decoding. Most often it shows only the first few or none, which a bare video
// element does too; rarely its media pipeline fails later and the element
// reports an error. The player then rightly leaves WebRTC, so a test that needs
// a moving picture loads the page again, up to this many times.
function reloadsWhenFrozen(page) {
  const linuxWebKit = process.platform === 'linux' &&
    page.context().browser().browserType().name() === 'webkit';
  return linuxWebKit ? 5 : 0;
}

// Load the camera page until the browser shows a moving picture. Any other
// failure to start is left to the test to report.
async function openMovingCamera(page, camera) {
  for (let reloads = 0; ; reloads++) {
    camera.liveRequests.length = 0;
    await page.goto('/camera?name=test');
    if (reloads === reloadsWhenFrozen(page)) return;
    const frozen = await page.evaluate(async () => {
      const video = document.getElementById('live-video');
      const deadline = performance.now() + 10000;
      let last = 0;
      let lastAt = performance.now();
      while (performance.now() < deadline) {
        await new Promise(resolve => setTimeout(resolve, 100));
        const quality = video.getVideoPlaybackQuality();
        const presented = quality.totalVideoFrames - quality.droppedVideoFrames;
        if (presented > 10) return false;
        // Only a playing video with a decoded picture can be frozen.
        if (presented !== last || video.paused || video.readyState < 2) {
          last = presented;
          lastAt = performance.now();
        } else if (performance.now() - lastAt > 2000) {
          return true;
        }
      }
      return false;
    });
    if (!frozen) return;
  }
}

// Count the seconds out of 20 in which the picture changes. With stopWhenFrozen,
// return null as soon as a playing video presents nothing new for two seconds,
// which is before the player gives up on it.
function countMovingSeconds(video, stopWhenFrozen) {
  // Sample the alternating picture independently of WebKit's MediaStream
  // clock and frame callbacks, which can lag behind the displayed video.
  return video.evaluate(async (v, stopWhenFrozen) => {
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 1;
    const ctx = canvas.getContext('2d', { willReadFrequently: true });
    const start = performance.now();
    const changes = new Set();
    let previous;
    let last;
    let lastAt = start;
    for (;;) {
      await new Promise(resolve => setTimeout(resolve, 100));
      const elapsed = performance.now() - start;
      if (elapsed >= 20000) return changes.size;
      const quality = v.getVideoPlaybackQuality();
      const presented = quality.totalVideoFrames - quality.droppedVideoFrames;
      if (presented !== last || v.paused || v.readyState < 2) {
        last = presented;
        lastAt = performance.now();
      } else if (stopWhenFrozen && performance.now() - lastAt > 2000) {
        return null;
      }
      ctx.drawImage(v, 0, 0, 1, 1);
      const [red, , blue] = ctx.getImageData(0, 0, 1, 1).data;
      if (Math.abs(red - blue) > 100) {
        const color = red > blue ? 'red' : 'blue';
        if (previous && color !== previous) changes.add(Math.floor(elapsed / 1000));
        previous = color;
      }
    }
  }, stopWhenFrozen);
}

test('a moving WebRTC picture stays live past the startup deadlines', async ({ page }) => {
  const camera = await serveWebRTC(page);
  const video = page.locator('#live-video');
  const maxReloads = reloadsWhenFrozen(page);
  // A picture that freezes near the end of a sample costs a whole attempt.
  if (maxReloads) test.slow();
  let movingSeconds = null;
  for (let reloads = 0; movingSeconds === null; reloads++) {
    await openMovingCamera(page, camera);
    await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/, { timeout: 10000 });
    await expect(page.locator('#stream-connecting')).toBeHidden();
    movingSeconds = await countMovingSeconds(video, reloads < maxReloads);
  }
  expect(camera.liveRequests.filter(url => url.endsWith('/webrtc/offer'))).toHaveLength(1);
  await expect(page.locator('#vc-time')).toHaveText('Live');
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
  expect(movingSeconds).toBeGreaterThan(15);
});

test('WebRTC stays live when even the first frame callback is delayed', async ({ page, browserName }) => {
  test.skip(browserName === 'firefox', 'MediaStream playback counters can stay zero in Firefox');
  await page.addInitScript(holdTimeUpdates => {
    // Exercise both early timeupdate and the last check at the deadline.
    if (holdTimeUpdates) {
      document.addEventListener('timeupdate', e => e.stopImmediatePropagation(), true);
    }
    const request = HTMLVideoElement.prototype.requestVideoFrameCallback;
    HTMLVideoElement.prototype.requestVideoFrameCallback = function(callback) {
      return request.call(this, this.id === 'live-video' ? () => {} : callback);
    };
  }, browserName === 'chromium');
  const camera = await serveWebRTC(page);
  await page.route('**/api/cameras/test/live.m3u8', () => {});
  await openMovingCamera(page, camera);
  const video = page.locator('#live-video');
  const presented = () => video.evaluate(v => {
    const q = v.getVideoPlaybackQuality();
    return q.totalVideoFrames - q.droppedVideoFrames;
  });
  await expect.poll(presented, { timeout: 10000 }).toBeGreaterThan(2);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  await expect(page.locator('#stream-connecting')).toBeHidden();
  const before = await presented();
  await expect.poll(presented).toBeGreaterThan(before + 2);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
});

test('late frame callbacks do not interrupt advancing WebRTC pictures', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Needs WebRTC playback quality counters');
  await page.clock.install();
  await page.addInitScript(() => {
    const request = HTMLVideoElement.prototype.requestVideoFrameCallback;
    HTMLVideoElement.prototype.requestVideoFrameCallback = function(callback) {
      return request.call(this, (...args) => {
        if (!window.holdCallbacks) callback(...args);
      });
    };
  });
  const camera = await serveWebRTC(page);
  await page.route('**/api/cameras/test/live.m3u8', () => {});
  await page.goto('/camera?name=test');
  const video = page.locator('#live-video');
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  // The watchdog must also work if timeupdate and frame callbacks
  // are both delayed past the deadline.
  const before = await video.evaluate(v => {
    window.holdCallbacks = true;
    document.addEventListener('timeupdate', e => e.stopImmediatePropagation(), true);
    return v.getVideoPlaybackQuality().totalVideoFrames;
  });
  await expect.poll(() => video.evaluate(v => {
    const q = v.getVideoPlaybackQuality();
    return q.totalVideoFrames - q.droppedVideoFrames;
  })).toBeGreaterThan(before + 2);
  await page.clock.fastForward(7000);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  expect(camera.liveRequests.filter(url => url.endsWith('/webrtc/offer'))).toHaveLength(1);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
});

test('frozen WebRTC video falls back while audio keeps playing', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Uses Chromium video counters and Web Audio in the sending peer');
  await page.clock.install();
  const camera = await serveWebRTC(page, { audio: true });
  const playlists = () => camera.liveRequests.filter(url => url.endsWith('/live.m3u8'));
  await page.route('**/api/cameras/test/live.m3u8', () => {});
  await page.goto('/camera?name=test');
  const video = page.locator('#live-video');
  await expect.poll(() => video.evaluate(v => v.getVideoPlaybackQuality().totalVideoFrames)).toBeGreaterThan(5);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);

  await page.keyboard.press('Space');
  await expect(video).toHaveJSProperty('paused', true);
  await page.clock.fastForward(10000);
  expect(playlists()).toHaveLength(0);
  await page.keyboard.press('Space');
  await expect(video).toHaveJSProperty('paused', false);

  await page.evaluate(() => window.startAudio());
  await expect.poll(() => page.evaluate(() => window.audioPackets())).toBeGreaterThan(0);
  await page.evaluate(() => window.freezePicture());
  const packets = await page.evaluate(() => window.audioPackets());
  await expect.poll(() => page.evaluate(() => window.audioPackets())).toBeGreaterThan(packets + 20);
  expect(await video.evaluate(v => v.srcObject.getAudioTracks()[0].readyState)).toBe('live');
  const setHidden = hidden => page.evaluate(value => {
    Object.defineProperty(document, 'hidden', { value, configurable: true });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  await setHidden(true);
  await page.clock.fastForward(10000);
  await setHidden(false);
  await page.clock.fastForward(3000);
  expect(playlists()).toHaveLength(0);
  await page.clock.fastForward(4000);
  await expect.poll(playlists, { timeout: 2000 }).toHaveLength(1);
  await expect(video).toHaveJSProperty('srcObject', null);
  await expect(page.locator('#vc-time')).toHaveText('Loading…');
  await expect(page.locator('#btn-go-live')).not.toHaveClass(/is-live/);
});

test('a frozen WebRTC picture reconnects after MSE fails without frame callbacks', async ({ page }, testInfo) => {
  test.skip(!['chromium-desktop', 'firefox-desktop'].includes(testInfo.project.name), 'Requires the desktop MSE path');
  await page.addInitScript(() => {
    HTMLVideoElement.prototype.requestVideoFrameCallback = undefined;
  });
  const camera = await serveWebRTC(page, { preferWebRTC: false });
  let sockets = 0;
  await page.routeWebSocket('**/api/cameras/test/mse/ws', socket => {
    sockets++;
    socket.send('video/mp4; codecs="unsupported"');
  });
  await page.goto('/camera?name=test');
  const video = page.locator('#live-video');
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(0.25);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  const original = await video.evaluate(v => v.srcObject.id);
  expect(sockets).toBe(1);
  await page.evaluate(() => window.freezePicture());
  await expect.poll(() => video.evaluate((v, id) => {
    return !!v.srcObject && v.srcObject.id !== id && v.currentTime > 0.25;
  }, original), { timeout: 14000 }).toBe(true);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  expect(camera.liveRequests.filter(url => url.endsWith('/webrtc/offer'))).toHaveLength(2);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
});

test('connecting loads one still behind the video while waiting for the first picture', async ({ page }) => {
  await mockCameraPage(page, { online: true, sleeping: false, cry: { enabled: true } });
  const snapshots = [];
  await page.route(/\/test\/snapshot(?:\?|$)/, route => {
    snapshots.push(route.request().url());
    return route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"/>' });
  });
  await page.route('**/webrtc/offer', () => {});
  await page.goto('/camera?name=test');
  const still = page.locator('#live-snapshot');
  await expect(still).toHaveJSProperty('naturalWidth', 320);
  await expect(page.locator('#stream-connecting')).toBeVisible();
  expect(snapshots).toHaveLength(1);
  // A media element without a picture can itself paint an opaque black rectangle.
  await page.locator('#live-video').evaluate(video => video.classList.remove('hidden'));
  await expect(still).toBeInViewport();
  expect(await still.evaluate(img => {
    const rect = img.getBoundingClientRect();
    const stack = document.elementsFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
    return stack.indexOf(img) >= 0 && stack.indexOf(img) < stack.indexOf(document.querySelector('#live-video'));
  })).toBe(true);
});

test('MSE starts near the live edge once and preserves a later pause', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Requires the MSE live path');
  const positions = await mseStartupPositions(page, [0, 1.5]);
  expect(positions[0]).toBeGreaterThan(1.5);
  expect(positions[0]).toBeLessThan(2);
  expect(positions[1]).toBe(positions[0]);
});

test('MSE leaves enough pictures to decode a cached burst', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Requires the MSE live path');
  const positions = await mseStartupPositions(page, [0]);
  expect(positions[0]).toBeCloseTo(1.4);
  expect(positions[1]).toBe(positions[0]);
});

async function mseStartupPositions(page, starts) {
  await mockCameraPage(page, { online: true, sleeping: false });
  await page.addInitScript(() => {
    MediaSource.prototype.addSourceBuffer = () => {
      const buffer = new EventTarget();
      buffer.buffered = { length: 0 };
      window.testBuffer = buffer;
      return buffer;
    };
  });
  await page.routeWebSocket('**/api/cameras/test/mse/ws', ws => {
    ws.send('video/mp4; codecs="avc1.64000c"');
  });
  await page.goto('/camera?name=test');
  await page.waitForFunction(() => window.testBuffer);
  return page.evaluate(starts => {
    const video = document.getElementById('live-video');
    Object.defineProperty(video, 'currentTime', { value: 0, writable: true });
    const buffer = window.testBuffer;
    buffer.dispatchEvent(new Event('updateend')); // init segment
    // Pause before a live audio track has joined the buffered video.
    togglePause();
    buffer.buffered = { length: starts.length, start: i => starts[i], end: i => i === starts.length - 1 ? 2 : 0.5 };
    buffer.dispatchEvent(new Event('updateend'));
    if (video.currentTime !== 0) throw new Error('moved during pause');
    togglePause();
    buffer.dispatchEvent(new Event('updateend'));
    const first = video.currentTime;
    video.pause();
    buffer.buffered.end = () => 5;
    buffer.dispatchEvent(new Event('updateend'));
    return [first, video.currentTime];
  }, starts);
}
