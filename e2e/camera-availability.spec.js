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
