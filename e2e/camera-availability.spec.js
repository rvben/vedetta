const { test, expect } = require('@playwright/test');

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

  await page.goto('/camera.html?name=test');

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

  await page.goto('/camera.html?name=test');

  await expect(page.getByRole('status').filter({ hasText: 'Camera offline' })).toBeVisible();
  await expect(page.getByText('Vedetta can’t reach this camera.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Try again' })).toHaveClass(/live-state-action-primary/);
  await expect(page.getByRole('link', { name: 'View recordings' })).toHaveAttribute('href', '/recordings.html');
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
  mocked.setStatus({ online: true, sleeping: false, stream_error: '' });
  await page.getByRole('button', { name: 'Try again' }).click();

  await expect.poll(() => mocked.statusRequestCount()).toBe(2);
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

  await page.goto('/camera.html?name=test');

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
  await page.goto('/camera.html?name=test');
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
    await page.goto('/camera.html?name=test');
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
  await page.goto('/camera.html?name=test');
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
  await page.goto('/camera.html?name=test');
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
  await page.goto('/camera.html?name=test');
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
  await page.goto('/camera.html?name=test');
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

test('a moving WebRTC picture stays live past the startup deadlines', async ({ page }) => {
  await page.clock.install();
  const camera = await mockCameraPage(page, { online: true, sleeping: false, cry: { enabled: true } });
  await page.route('**/api/cameras/test/webrtc/offer', async route => {
    const answer = await page.evaluate(async offer => {
      const peer = new RTCPeerConnection({ iceServers: [] });
      await peer.setRemoteDescription(offer);
      const canvas = document.createElement('canvas');
      const context = canvas.getContext('2d');
      let count = 0;
      setInterval(() => {
        context.fillStyle = count++ % 2 ? 'red' : 'blue';
        context.fillRect(0, 0, canvas.width, canvas.height);
      }, 100);
      const stream = canvas.captureStream(10);
      peer.addTrack(stream.getVideoTracks()[0], stream);
      await peer.setLocalDescription(await peer.createAnswer());
      if (peer.iceGatheringState !== 'complete') {
        await new Promise(resolve => {
          peer.onicegatheringstatechange = () => {
            if (peer.iceGatheringState === 'complete') resolve();
          };
        });
      }
      return peer.localDescription.toJSON();
    }, route.request().postDataJSON());
    await route.fulfill({ json: answer });
  });
  await page.goto('/camera.html?name=test');
  const video = page.locator('#live-video');
  await expect.poll(() => video.evaluate(v => v.currentTime), { timeout: 10000 }).toBeGreaterThan(0.25);
  await expect(page.locator('#stream-connecting')).toBeHidden();
  const position = await video.evaluate(v => v.currentTime);
  await page.clock.fastForward(20000);
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(position + 0.25);
  await expect(page.locator('#vc-time')).toHaveText('Live');
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  expect(camera.liveRequests.some(url => url.endsWith('/live.m3u8'))).toBe(false);
});
