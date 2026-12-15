const { test, expect } = require('@playwright/test');
test.use({ serviceWorkers: 'block' });

async function captureReview(page, testInfo, name) {
  if (!process.env.VEDETTA_BABY_VISUAL_DIR || !['chromium-desktop', 'webkit-mobile'].includes(testInfo.project.name)) return;
  const fs = require('node:fs');
  const path = require('node:path');
  fs.mkdirSync(process.env.VEDETTA_BABY_VISUAL_DIR, { recursive: true });
  await page.screenshot({ path: path.join(process.env.VEDETTA_BABY_VISUAL_DIR, testInfo.project.name + '-' + name + '.png'), fullPage: true });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
}

async function cameraFixtures(page, options = {}) {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (options.handle && options.handle(route, path)) return;
    if (path === '/api/cameras/nursery') return route.fulfill({ json: { name: 'nursery', online: !!options.online, sleeping: false, ptz: true, cry_delivery: { state: options.delivery || 'accepted' }, cry: { state: 'listening', alerts: true, last_analyzed: new Date().toISOString() } } });
    if (path.endsWith('/live.m3u8')) return route.fulfill({ body: '#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nsegment.mp4', contentType: 'application/vnd.apple.mpegurl' });
    return route.fulfill({ json: {} });
  });
  await page.route('**/partials/**', route => route.fulfill({ body: '', contentType: 'text/html' }));
}

async function openLiveHLS(page, options = {}) {
  await page.addInitScript(() => {
    window.RTCPeerConnection = class { addTransceiver() {} createOffer() { return Promise.reject(new Error('No route')); } close() {} };
    HTMLMediaElement.prototype.canPlayType = () => '';
  });
  await page.route('**/hls.min.js', route => route.fulfill({ contentType: 'application/javascript', body: `
    window.__hlsSources = []; window.__hlsDestroyed = 0;
    window.Hls = class {
      static Events = {MANIFEST_PARSED:'manifest', ERROR:'error'};
      static isSupported() { return true; }
      on() {}
      loadSource(url) { window.__hlsSources.push(url); }
      attachMedia(video) {
        // Reset the previous source just as a new MediaSource would.
        video.removeAttribute('src');
        video.load();
        video.play = () => Promise.resolve();
      }
      destroy() { window.__hlsDestroyed++; }
    };
  ` }));
  await cameraFixtures(page, { online: true, handle: options.handle });
  await page.goto('/camera?name=nursery');
  if (options.warming) await options.warming();
  await expect.poll(() => page.evaluate(() => window.__hlsSources)).toContain('/api/cameras/nursery/live.m3u8');
}

test('cold HLS previews motion until the first decoded video frame', async ({ page }) => {
  await page.addInitScript(() => {
    HTMLVideoElement.prototype.requestVideoFrameCallback = cb => { window.nextFrame = cb; return 1; };
    HTMLVideoElement.prototype.cancelVideoFrameCallback = () => {};
  });
  const preview = page.locator('#live-viewport img[src$="/mjpeg"]');
  const live = page.locator('#btn-go-live');
  let playlist;
  await openLiveHLS(page, {
    handle(route, path) {
      if (path.endsWith('/live.m3u8')) { playlist = route; return true; }
      if (path.endsWith('/mjpeg')) return route.fulfill({ path: 'internal/api/static/icon-192.png' });
    },
    async warming() {
      await expect(preview).toBeVisible({ timeout: 3000 });
      await expect(preview).toHaveJSProperty('naturalWidth', 192);
      await expect(page.locator('#stream-connecting')).toBeVisible();
      await expect(live).not.toHaveClass(/is-live/);
      await playlist.fulfill({ body: '#EXTM3U', contentType: 'application/vnd.apple.mpegurl' });
    },
  });
  await expect(preview).toBeVisible();
  await page.locator('#live-video').evaluate(v => {
    Object.defineProperty(v, 'paused', { value: false });
    v.dispatchEvent(new Event('playing'));
    window.nextFrame();
  });
  await expect(live).toHaveClass(/is-live/);
  await expect(preview).toHaveCount(0);
});

test('hiding the page stops the preview without interrupting HLS startup', async ({ page }) => {
  let playlist;
  const preview = page.locator('#live-viewport img[src$="/mjpeg"]');
  await openLiveHLS(page, {
    handle(route, path) {
      if (path.endsWith('/live.m3u8')) { playlist = route; return true; }
      if (path.endsWith('/mjpeg')) return route.fulfill({ path: 'internal/api/static/icon-192.png' });
    },
    async warming() {
      await expect(preview).toBeVisible();
      await page.evaluate(() => {
        Object.defineProperty(document, 'hidden', { value: true, configurable: true });
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await expect(preview).toHaveCount(0, { timeout: 1000 });
      await playlist.fulfill({ body: '#EXTM3U', contentType: 'application/vnd.apple.mpegurl' });
    },
  });
});

test('warm HLS skips the preview request', async ({ page }) => {
  await page.clock.install();
  let requests = 0;
  await openLiveHLS(page, { handle(route, path) {
    if (path.endsWith('/mjpeg')) requests++;
  } });
  await page.clock.fastForward(1000);
  expect(requests).toBe(0);
});

test('failed live connection falls back to audio-capable HLS and cleans up', async ({ page }) => {
  await openLiveHLS(page);
  await expect(page.locator('#btn-mute')).toBeEnabled();
  expect(await page.evaluate(() => currentStream)).toBe('hls');
  await page.evaluate(() => stopStream());
  expect(await page.evaluate(() => window.__hlsDestroyed)).toBe(1);
});

async function openLegacyHLS(page, frames) {
  await page.clock.install();
  await page.addInitScript(() => { HTMLVideoElement.prototype.requestVideoFrameCallback = undefined; });
  await openLiveHLS(page);
  const video = page.locator('#live-video');
  await video.evaluate((v, frames) => {
    Object.defineProperties(v, {
      paused: { value: false, writable: true },
      readyState: { value: 4 },
      videoWidth: { value: 320 },
      videoHeight: { value: 180 },
      currentTime: { configurable: true, get: () => performance.now() / 1000 },
    });
    v.getVideoPlaybackQuality = frames === null ? undefined :
      () => ({ totalVideoFrames: frames, droppedVideoFrames: 0 });
    v.dispatchEvent(new Event('playing'));
  }, frames);
  return video;
}

test('HLS leaves Live when audio advances but the picture freezes without frame callbacks', async ({ page }) => {
  const video = await openLegacyHLS(page, 10);
  const live = page.locator('#btn-go-live');
  await expect(live).toHaveClass(/is-live/);
  await page.clock.fastForward(6500);
  await video.evaluate(v => {
    v.getVideoPlaybackQuality = () => ({ totalVideoFrames: 20, droppedVideoFrames: 0 });
    v.dispatchEvent(new Event('timeupdate'));
  });
  await page.clock.fastForward(6000);
  await expect(live).toHaveClass(/is-live/);
  await video.evaluate(v => {
    v.getVideoPlaybackQuality = () => ({ totalVideoFrames: 24, droppedVideoFrames: 4 });
    v.dispatchEvent(new Event('timeupdate'));
  });
  await page.clock.fastForward(2500);
  await expect(page.locator('#live-reconnecting')).toBeVisible({ timeout: 800 });
  await expect(live).not.toHaveClass(/is-live/);
  expect(await page.evaluate(() => window.__hlsDestroyed)).toBe(1);
});

test('HLS dimensions and an advancing clock cannot substitute for the first picture', async ({ page }) => {
  const video = await openLegacyHLS(page, 0);
  await page.clock.fastForward(6500);
  await video.evaluate(v => v.dispatchEvent(new Event('timeupdate')));
  await expect(page.locator('#btn-go-live')).not.toHaveClass(/is-live/);
  await expect(page.locator('#stream-connecting')).toBeVisible();
  await page.clock.fastForward(2000);
  await expect(page.locator('#live-reconnecting')).toBeVisible({ timeout: 800 });
});

test('HLS reads sparse frame counts at the deadline and resets them on restart', async ({ page }) => {
  const video = await openLegacyHLS(page, 10);
  const live = page.locator('#btn-go-live');
  await expect(live).toHaveClass(/is-live/);
  await video.evaluate(v => {
    v.getVideoPlaybackQuality = () => ({ totalVideoFrames: 15, droppedVideoFrames: 0 });
  });
  await page.clock.fastForward(9000);
  await expect(live).toHaveClass(/is-live/);
  await video.evaluate(v => v.dispatchEvent(new Event('error')));
  await expect(live).not.toHaveClass(/is-live/);
  await page.clock.fastForward(1200);
  await expect.poll(() => page.evaluate(() => window.__hlsSources.length)).toBe(2);
  await video.evaluate(v => {
    v.getVideoPlaybackQuality = () => ({ totalVideoFrames: 1, droppedVideoFrames: 0 });
    v.dispatchEvent(new Event('playing'));
  });
  await expect(live).toHaveClass(/is-live/);
  await page.clock.fastForward(7200);
  await expect(live).toHaveClass(/is-live/);
  expect(await page.evaluate(() => window.__hlsDestroyed)).toBe(1);
});

test('HLS without frame telemetry checks the clock and tolerates a pause', async ({ page }) => {
  const video = await openLegacyHLS(page, null);
  await page.clock.fastForward(9000);
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
  await video.evaluate(v => {
    // The picture can advance after the last clock sample but before pause.
    // Leave that progress unreported, then freeze through the entire resume.
    Object.defineProperty(v, 'currentTime', { value: v.currentTime + 0.5 });
    v.paused = true;
  });
  await page.clock.fastForward(10000);
  expect(await page.evaluate(() => window.__hlsDestroyed)).toBe(0);
  await video.evaluate(v => {
    v.paused = false;
    v.dispatchEvent(new Event('play'));
  });
  await page.clock.fastForward(9000);
  await expect(page.locator('#live-reconnecting')).toBeVisible({ timeout: 800 });
});

test('HLS gives frame callbacks a fresh deadline after the page becomes visible', async ({ page }) => {
  await page.clock.install();
  await page.addInitScript(() => {
    HTMLVideoElement.prototype.requestVideoFrameCallback = callback => {
      window.nextFrame = callback;
      return 1;
    };
    HTMLVideoElement.prototype.cancelVideoFrameCallback = () => { window.nextFrame = null; };
  });
  await openLiveHLS(page);
  const live = page.locator('#btn-go-live');
  await page.locator('#live-video').evaluate(v => {
    Object.defineProperty(v, 'paused', { value: false });
    v.dispatchEvent(new Event('playing'));
  });
  await expect(live).not.toHaveClass(/is-live/);
  await page.evaluate(() => window.nextFrame());
  await expect(live).toHaveClass(/is-live/);
  const setHidden = hidden => page.evaluate(value => {
    Object.defineProperty(document, 'hidden', { value, configurable: true });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  await setHidden(true);
  await page.clock.fastForward(11000);
  await setHidden(false);
  await page.clock.fastForward(7000);
  await expect(live).toHaveClass(/is-live/);
  await page.clock.fastForward(1500);
  await expect(page.locator('#live-reconnecting')).toBeVisible({ timeout: 800 });
  expect(await page.evaluate(() => window.nextFrame)).toBeNull();
});

test('camera controls stay collapsed and provider failure does not stop recognition', async ({ page }, testInfo) => {
  await cameraFixtures(page, { delivery: 'failed' });
  await page.goto('/camera?name=nursery');
  await expect(page.locator('#cry-state')).toHaveText('Listening');
  await expect(page.locator('#cry-mode')).toHaveText('Pushover failed');
  await expect(page.getByRole('button', { name: 'Pan up' })).toBeHidden();
  // PTZ is discovered independently from initial status in the real app.
  await page.evaluate(() => document.getElementById('ptz-controls').classList.remove('hidden'));
  await page.getByRole('button', { name: 'Camera controls', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Pan up' })).toBeVisible();
  await page.getByRole('button', { name: 'Camera controls', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Pan up' })).toBeHidden();
  await expect(page.locator('section#cry-monitor')).toHaveCount(0);
  for (const theme of ['dark', 'light']) {
    await page.evaluate(theme => localStorage.setItem('vedetta-theme', theme), theme);
    await page.reload();
    await expect(page.locator('#cry-mode')).toHaveText('Pushover failed');
    await captureReview(page, testInfo, 'camera-' + theme);
  }
});

test('crying filter survives reload and switches to cry episodes rather than object activities', async ({ page }) => {
  let requested = '';
  await page.route('**/api/**', route => route.fulfill({ json: { items: [], total: 0 } }));
  await page.route('**/partials/**', route => {
    const url = new URL(route.request().url());
    if (url.pathname === '/partials/events-gallery') requested = url.search;
    return route.fulfill({ body: '', contentType: 'text/html', headers: { 'X-Total-Count': '0' } });
  });
  await page.goto('/events?kind=cry&camera=nursery');
  await expect(page.getByRole('button', { name: 'Crying', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => requested).toContain('kind=cry');
  await page.reload();
  await expect(page.getByRole('button', { name: 'Crying', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('button', { name: 'All types', exact: true }).click();
  await expect(page).not.toHaveURL(/kind=cry/);
});

test('cry settings can be changed through the camera settings form', async ({ page }, testInfo) => {
  let saved;
  await cameraFixtures(page, { handle: (route, path) => {
    if (path === '/api/cameras/manage') {
      route.fulfill({ json: { cameras: [{ index: 0, name: 'nursery', url: 'rtsp://camera/stream', enabled: true, cry: { enabled: true, alerts: true, threshold: .20000000298023224, cooldown_seconds: 60 } }] } }); return true;
    }
    if (path === '/api/cameras/manage/0') { saved = route.request().postDataJSON(); route.fulfill({ json: { status: 'ok', restart_required: true } }); return true; }
  } });
  await page.goto('/camera?name=nursery');
  await page.getByRole('tab', { name: 'Settings', exact: true }).click();
  await expect(page.getByLabel('Detect crying', { exact: true })).toBeChecked();
  await expect(page.getByLabel('Detection threshold', { exact: true })).toHaveValue('0.2');
  expect(await page.locator('#cam-set-cry-threshold').evaluate(el => el.checkValidity())).toBe(true);
  await captureReview(page, testInfo, 'settings');
  await page.getByLabel('Detection threshold', { exact: true }).fill('0.33');
  await page.getByLabel('Time between alerts (seconds)', { exact: true }).fill('120');
  await page.locator('#camera-panel-settings').getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect.poll(() => saved && saved.cry).toEqual({ enabled: true, alerts: true, threshold: .33, cooldown_seconds: 120 });
  await expect(page.locator('#cam-settings-status')).toHaveText('Saved');
  await page.getByLabel('Detect crying', { exact: true }).uncheck();
  await expect(page.getByLabel('Send crying alerts', { exact: true })).not.toBeChecked();
  await expect(page.getByLabel('Send crying alerts', { exact: true })).toBeDisabled();
});

test('an invalid cry field blocks saving but never removing the camera', async ({ page }) => {
  const requests = [];
  await cameraFixtures(page, { handle: (route, path) => {
    if (path === '/api/cameras/manage') {
      route.fulfill({ json: { cameras: [{ index: 0, name: 'nursery', url: 'rtsp://camera/stream', enabled: true, cry: { enabled: true, alerts: false, threshold: 0.2, cooldown_seconds: 60 } }] } }); return true;
    }
    if (path === '/api/cameras/manage/0') { requests.push(route.request().method()); route.fulfill({ json: { status: 'ok' } }); return true; }
  } });
  await page.goto('/camera?name=nursery');
  await page.getByRole('tab', { name: 'Settings', exact: true }).click();
  await expect(page.getByLabel('Detection threshold', { exact: true })).toHaveValue('0.2');
  await page.getByLabel('Detection threshold', { exact: true }).fill('5');

  await page.locator('#camera-panel-settings').getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(page.locator('#cam-settings-status')).not.toHaveText('Saving…');
  expect(requests).toEqual([]);

  await page.locator('#camera-panel-settings').getByRole('button', { name: 'Remove camera', exact: true }).click();
  await page.locator('#confirm-ok-btn').click();
  await expect.poll(() => requests).toEqual(['DELETE']);
});
