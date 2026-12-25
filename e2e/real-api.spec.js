const { test, expect } = require('@playwright/test');
const fs = require('node:fs/promises');
const path = require('node:path');

test.use({ baseURL: 'http://127.0.0.1:4175', serviceWorkers: 'block' });

async function signIn(page) {
  await page.goto('/login');
  await page.getByLabel('Username', { exact: true }).fill('admin');
  await page.getByLabel('Password', { exact: true }).fill('secret');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page).toHaveURL(/\/$/);
}

test('legacy bookmarks keep the query and fragment without another navigation', async ({ page }) => {
  await signIn(page);
  const documents = [];
  page.on('request', request => {
    if (request.isNavigationRequest()) documents.push(new URL(request.url()).pathname);
  });
  const suffix = '?id=browser-event&camera=front%20door#clip';
  await page.goto('/event.html' + suffix);
  await expect(page).toHaveURL('/event' + suffix);
  expect(documents).toEqual(['/event.html']);
  await page.reload();
  await expect(page).toHaveURL('/event' + suffix);
  expect(documents).toEqual(['/event.html', '/event']);
});

test('sign-in keeps the section from a bookmarked settings link', async ({ page }) => {
  await page.goto('/settings.html?from=shortcut#recording');
  await expect(page).toHaveURL(url => url.pathname === '/login' && url.hash === '#recording');
  await page.getByLabel('Username', { exact: true }).fill('admin');
  await page.getByLabel('Password', { exact: true }).fill('secret');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page).toHaveURL('/settings?from=shortcut#recording');
});

test('real authentication rejects invalid credentials and signs in', async ({ page }) => {
  await page.goto('/events');
  await expect(page).toHaveURL(url => url.pathname === '/login' && url.searchParams.get('next') === '/events');
  await page.getByLabel('Username', { exact: true }).fill('admin');
  await page.getByLabel('Password', { exact: true }).fill('wrong');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.locator('#status')).toHaveText('invalid credentials');
  await page.getByLabel('Password', { exact: true }).fill('secret');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.waitForURL(url => url.pathname === '/events', { waitUntil: 'domcontentloaded' });
  await expect(page.locator('.activity-card')).toHaveCount(2);
});

test('recording seeks follow the camera clock across gaps and continue at the hour', async ({ page, browserName }) => {
  await signIn(page);
  // Apple WebKit supports native HLS. Linux WebKit needs the bundled player.
  // Both paths use the same authenticated playlist, segments and media clock.
  const native = browserName === 'webkit' && await page.evaluate(() =>
    !!document.createElement('video').canPlayType('application/vnd.apple.mpegurl'));
  if (native) await page.route('**/lib/hls.min.js', route => route.abort());
  const starts = new Set();
  page.on('request', request => {
    const url = new URL(request.url());
    if (url.pathname === '/api/cameras/seek/playback.m3u8') starts.add(url.searchParams.get('start'));
  });
  const start = '2026-06-10T12:00:00.000Z';
  await page.goto('/camera?name=seek&t=' + start);
  const video = page.locator('#live-video');
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(0);
  await page.keyboard.press('Space');
  await expect(video).toHaveJSProperty('paused', true);

  async function seek(seconds, instant) {
    const { label, clock, accessible } = await page.evaluate(async ({ seconds, instant }) => {
      const video = document.getElementById('live-video');
      const slider = document.getElementById('vc-progress');
      const sought = new Promise(resolve => video.addEventListener('seeked', resolve, { once: true }));
      slider.value = String(seconds);
      slider.dispatchEvent(new Event('input', { bubbles: true }));
      await sought;
      return {
        label: new Date(instant).toTimeString().slice(0, 8),
        clock: document.getElementById('vc-time').textContent,
        accessible: slider.getAttribute('aria-valuetext'),
      };
    }, { seconds, instant });
    expect(clock).toBe(label);
    expect(accessible).toBe('Recording at ' + label);
  }

  await seek(198.05, '2026-06-10T12:56:42.450Z');
  await seek(0.65, '2026-06-10T12:00:00.650Z');
  // The timeline can jump almost an hour while moving only 40ms in media.
  await video.evaluate(async v => {
    const sought = new Promise(resolve => v.addEventListener('seeked', resolve, { once: true }));
    v.currentTime = 197.76;
    await sought;
    window.seekWithinLoadedPlayback(new Date('2026-06-10T12:56:42.200Z'));
  });
  await expect.poll(() => video.evaluate(v => v.seeking ? null : v.currentTime)).toBeCloseTo(197.8, 3);
  await seek(394.8, '2026-06-10T12:59:59.200Z');
  await page.keyboard.press('Space');
  await expect.poll(() => Array.from(starts)).toEqual([start, '2026-06-10T13:00:00.000Z']);
});

test('late WebRTC configuration cannot take over a playing recording', async ({ page }) => {
  await signIn(page);
  // Hold the configuration deadline while the real media decoder starts.
  // The media clock advances independently of the page timers.
  const now = Date.now();
  await page.clock.install({ time: now });
  await page.clock.pauseAt(now + 60000);
  // A camera with live audio starts WebRTC before any other transport.
  await page.route('**/api/cameras/seek', route => route.fulfill({
    json: { name: 'seek', online: true, sleeping: false, cry: { enabled: true } },
  }));
  let config;
  await page.route('**/api/streaming/ice-servers', route => { config = route; });
  let offers = 0;
  await page.route('**/api/cameras/seek/webrtc/offer', route => {
    offers++;
    return route.fulfill({ status: 503 });
  });
  await page.goto('/camera?name=seek');
  await expect(page.locator('#stream-connecting')).toBeVisible();
  await expect.poll(() => !!config).toBe(true);
  await page.evaluate(() => window.startPlayback(new Date('2026-06-10T12:00:00Z')));
  const video = page.locator('#live-video');
  await expect.poll(async () => {
    await page.clock.runFor(100);
    return video.evaluate(v => v.currentTime);
  }, { timeout: 15000 }).toBeGreaterThan(0);
  const position = await video.evaluate(v => v.currentTime);
  const response = page.waitForResponse('**/api/streaming/ice-servers');
  await config.fulfill({ json: { ice_servers: [] } });
  await (await response).finished();
  await page.clock.resume();
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(position + 0.5);
  await expect(page.locator('#stream-connecting')).toBeHidden();
  expect(offers).toBe(0);
});

test('real event evidence decodes H.264 and downloads the exact clip', async ({ page }) => {
  await signIn(page);
  await page.goto('/event?id=browser-event');
  await page.getByRole('button', { name: 'Play clip' }).click();
  const video = page.getByLabel('Event video clip');
  await expect(video).toHaveJSProperty('videoWidth', 320);
  await expect.poll(() => video.evaluate(element => element.currentTime)).toBeGreaterThan(0);
  await expect(video).toHaveJSProperty('error', null);
  const response = await page.request.get('/api/events/browser-event/clip?download=1');
  expect(response.ok()).toBe(true);
  expect(response.headers()['content-disposition']).toContain('attachment');
  expect(await response.body()).toEqual(await fs.readFile(path.join(__dirname, 'fixtures/clip.mp4')));
  const range = await page.request.get('/api/events/browser-event/clip', { headers: { Range: 'bytes=0-63' } });
  expect(range.status()).toBe(206);
  expect((await range.body()).length).toBe(64);
});

test('recognition and recording settings persist through the real API', async ({ page }, testInfo) => {
  // Mutating one shared disposable server is deliberately confined to one
  // project. The read-only acceptance flows above run in every browser.
  test.skip(testInfo.project.name !== 'chromium-desktop', 'one isolated persistence scenario');
  await signIn(page);
  await page.goto('/objects');
  const slider = page.locator('#thresh-1');
  // A retry shares the disposable server with the failed attempt. Change the
  // value in either state so persistence is still exercised on every attempt.
  await expect(slider).toHaveValue(/^0\.7[23]$/);
  const threshold = await slider.inputValue() === '0.72' ? '0.73' : '0.72';
  await slider.focus();
  await slider.press(threshold === '0.73' ? 'ArrowRight' : 'ArrowLeft');
  await expect(page.locator('#toasts')).toContainText(`Threshold set to ${Math.round(Number(threshold) * 100)}%`);
  await page.reload();
  await expect(slider).toHaveValue(threshold);
  await page.goto('/people');
  const name = page.locator('#name-input-1');
  await expect(name).toHaveValue(/^(Visitor|Known visitor)$/);
  const visitor = await name.inputValue() === 'Visitor' ? 'Known visitor' : 'Visitor';
  await name.fill(visitor);
  await name.press('Tab');
  await expect(page.locator('#toasts')).toContainText(visitor);
  await page.reload();
  await expect(name).toHaveValue(visitor);
  // The form appears before its initial settings request completes. Wait for
  // hydration before editing, or that response can overwrite the new value.
  const settingsResponse = page.waitForResponse(response =>
    response.url().endsWith('/api/settings/recording') && response.request().method() === 'GET');
  await page.goto('/settings#recording');
  const settings = await (await settingsResponse).json();
  const retention = page.getByLabel('Continuous retention (days)', { exact: true });
  await expect(retention).toHaveValue(String(settings.retain_days));
  const days = Number(settings.retain_days) === 14 ? '15' : '14';
  await retention.fill(days);
  await page.locator('#recording-form').getByRole('button', { name: 'Save changes' }).click();
  await expect(page.locator('#rec-status')).toContainText('Saved');
  await page.reload();
  await expect(retention).toHaveValue(days);
});


test('a stream moved to another address asks for its password again', async ({ page }) => {
  await signIn(page);
  await page.goto('/camera?name=seek');
  await page.getByRole('tab', { name: 'Settings', exact: true }).click();
  const url = page.getByLabel('RTSP URL', { exact: true });
  await expect(url).toHaveValue('rtsp://192.0.2.10/stream2');
  await expect(page.locator('#cam-set-creds-hint')).toBeVisible();

  await url.fill('rtsp://198.51.100.7/stream2');
  const answer = page.waitForResponse(response => response.url().endsWith('/api/cameras/manage/0') && response.request().method() === 'PUT');
  await page.locator('#camera-panel-settings').getByRole('button', { name: 'Save changes', exact: true }).click();
  expect((await answer).status()).toBe(400);
  const status = page.locator('#cam-settings-status');
  await expect(status).toContainText('The RTSP URL has a new address');
  await expect(status).toBeInViewport();
  const room = await status.evaluate(node => node.clientWidth / node.parentElement.clientWidth);
  expect(room, 'the message has room for whole sentences').toBeGreaterThan(0.6);
  await expect(page.locator('#cam-settings-restart')).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);

  await page.reload();
  await page.getByRole('tab', { name: 'Settings', exact: true }).click();
  await expect(url).toHaveValue('rtsp://192.0.2.10/stream2');
});

test('real setup creates the account and completes with no camera hardware', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'chromium-desktop', 'one disposable first-run installation');
  const fixture = await (await page.request.get('/__browser/setup')).json();
  // Camera discovery is the hardware boundary. Abort it rather than scanning
  // the host LAN; account creation, setup cookies and completion remain real.
  await page.route('**/api/discover', route => route.abort());
  await page.goto(fixture.url + '/setup');
  await page.locator('#admin-form').getByLabel('Setup code', { exact: true }).fill(fixture.code);
  await page.getByLabel('Username', { exact: true }).fill('browser-admin');
  await page.getByLabel('Password', { exact: true }).fill('browser-password');
  await page.getByLabel('Confirm password', { exact: true }).fill('browser-password');
  await page.locator('#admin-submit').click();
  await expect(page.getByRole('heading', { name: 'Add cameras' })).toBeVisible();
  await expect(page.locator('#scan-error')).toBeVisible();
  const complete = page.waitForResponse(response => response.url().endsWith('/api/setup/complete') && response.request().method() === 'POST');
  await page.getByRole('button', { name: 'Finish setup' }).click();
  expect((await complete).ok()).toBe(true);
  const persisted = await (await page.request.get('http://127.0.0.1:4175/__browser/setup')).json();
  expect(persisted.valid_account).toBe(true);
  expect(persisted.completed).toBe(true);
});


test('a real saved doorbell ring is acknowledged and its evidence survives ending', async ({ page }) => {
  await signIn(page);
  await page.goto('/doorbell');
  await expect(page.locator('.event-card')).toHaveCount(1);
  await page.goto('/doorbell-answer?camera=doorbell&event=browser-ring');
  await expect(page.locator('#doorstep-answered-copy')).toHaveText('Answered by admin');
  await expect(page.locator('#doorstep-snapshot')).toHaveJSProperty('naturalWidth', 320);
  await expect(page.locator('#doorstep-talk')).toBeDisabled();
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(page.locator('#doorstep-ended')).toBeVisible();
  await expect(page.locator('#doorstep-ended-copy')).toContainText('saved evidence remains');
  const evidence = await page.request.get('/api/events/browser-ring/snapshot');
  expect(evidence.ok()).toBe(true);
  const ring = await (await page.request.get('/api/events/browser-ring')).json();
  expect(ring.answered_by).toBe('admin');
});

test('a silent MSE connection recovers after the last buffered picture', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'chromium-desktop', 'One viewer drives the shared live fixture');
  await signIn(page);
  const players = [];
  page.on('request', request => {
    if (new URL(request.url()).pathname === '/lib/hls.min.js') players.push(request.url());
  });
  await page.clock.install();
  const clients = [];
  page.on('websocket', socket => {
    if (socket.url().endsWith('/live_test/mse/ws')) clients.push(socket);
  });
  await page.goto('/camera?name=live_test');
  const video = page.locator('#live-video');
  // The initial seek can set currentTime before a picture has decoded.
  await expect.poll(() => video.evaluate(v =>
    !v.seeking && v.currentTime > 0.25 && v.getVideoPlaybackQuality().totalVideoFrames > 1)).toBe(true);
  await expect(video).toHaveJSProperty('videoWidth', 320);
  expect(players).toEqual([]);
  const source = await video.getAttribute('src');
  await expect(page.locator('#stream-connecting')).toBeHidden();
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);

  await page.keyboard.press('Space');
  await expect(video).toHaveJSProperty('paused', true);
  await page.clock.fastForward(10000);
  await expect(video).toHaveAttribute('src', source);
  expect(clients).toHaveLength(1);
  await page.keyboard.press('Space');

  await expect.poll(() => clients.length, { timeout: 14000 }).toBe(2);
  expect(clients[0].isClosed()).toBe(true);
  await expect.poll(() => video.evaluate((v, old) =>
    v.currentSrc.startsWith('blob:') && v.currentSrc !== old && !v.seeking && v.currentTime > 0.25 &&
    v.getVideoPlaybackQuality().totalVideoFrames > 1, source)).toBe(true);
  await expect(page.locator('#stream-connecting')).toBeHidden();
  await expect(page.locator('#btn-go-live')).toHaveClass(/is-live/);
});

test('event evidence and values fit a phone before playback', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await page.goto('/event?id=browser-event');
  await expect(page.locator('#play-overlay')).toBeVisible();
  for (const selector of ['.event-media', '.event-sidebar', '.meta-row .val']) {
    const right = await page.locator(selector).evaluateAll(nodes =>
      Math.max(...nodes.map(node => node.getBoundingClientRect().right)));
    expect(right, selector).toBeGreaterThan(0);
    expect(right, selector).toBeLessThanOrEqual(390);
  }
});

test('compact camera actions stay clear of status and captions at 320px', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await signIn(page);
  await page.waitForLoadState('domcontentloaded');
  // Hold the dashboard script so the browser can paint the control before
  // its change handler is registered.
  const script = Promise.withResolvers();
  await page.route('**/app.js', route => script.resolve(route), { times: 1 });
  await page.reload({ waitUntil: 'commit' });
  const density = page.locator('#dashboard-density-select');
  const route = await script.promise;
  try {
    await expect(density).toBeDisabled();
  } finally {
    await route.continue();
  }
  await density.selectOption('compact');
  await expect(page.locator('#camera-grid')).toHaveAttribute('data-density', 'compact');
  const tile = page.locator('#camera-grid .cam-card').first();
  await expect(tile.locator('.cam-pin')).toBeVisible();
  const bounds = await tile.evaluate(card => {
    const rect = selector => card.querySelector(selector).getBoundingClientRect();
    const pin = rect('.cam-pin');
    const toggle = rect('.cam-toggle-btn');
    const badge = rect('.cam-live-badge');
    const name = rect('.cam-name');
    return {
      width: card.offsetWidth,
      statusClear: badge.right <= pin.left || badge.top >= Math.max(pin.bottom, toggle.bottom),
      captionClear: name.top >= Math.max(pin.bottom, toggle.bottom)
    };
  });
  expect(bounds.width).toBeLessThan(160);
  expect(bounds.statusClear).toBe(true);
  expect(bounds.captionClear).toBe(true);
  await tile.locator('.cam-pin').click();
  await expect(tile.locator('.cam-pin')).toHaveAttribute('aria-pressed', 'true');
  await page.reload();
  await expect(tile.locator('.cam-pin')).toHaveAttribute('aria-pressed', 'true');
});

test('doorbell falls back to playable HLS when WebRTC fails', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'Native WebKit playlist requests can bypass browser routing');
  await signIn(page);
  await page.route('**/api/cameras/doorbell/webrtc/offer?quality=low', route => route.fulfill({ status: 503 }));
  // Supply an authenticated fMP4 playlist and real segments without a live camera.
  await page.route('**/api/cameras/doorbell/live.m3u8?quality=low', async route => {
    const response = await page.request.get('/api/cameras/seek/playback.m3u8?start=2026-06-10T12:00:00Z&duration=3600');
    expect(response.ok()).toBe(true);
    await route.fulfill({ response });
  });
  await page.goto('/doorbell-answer?camera=doorbell');
  const video = page.locator('#doorstep-video');
  await expect(page.locator('#doorstep-live-label')).toHaveText('LIVE', { timeout: 10000 });
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(0.25);
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(video).toHaveJSProperty('paused', true);
  await expect(video).not.toHaveAttribute('src');
});

test('a saved answer and its snapshot can arrive separately after End', async ({ page }) => {
  await signIn(page);
  const answer = Promise.withResolvers();
  const snapshot = Promise.withResolvers();
  await page.route('**/api/cameras/doorbell/doorbell/browser-ring/answer', route => answer.resolve(route));
  await page.route('**/api/events/browser-ring/snapshot', route => snapshot.resolve(route));
  await page.goto('/doorbell-answer?camera=doorbell&event=browser-ring', { waitUntil: 'domcontentloaded' });
  const reply = await answer.promise;
  const response = await reply.fetch();
  expect(response.ok()).toBe(true);
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(page.locator('#doorstep-ended-copy')).toContainText('Waiting for confirmation');
  await reply.fulfill({ response });
  const receipt = page.locator('#ring-receipt');
  await expect(receipt).toContainText('Answered by admin');
  await expect(receipt.locator('img')).toHaveCount(0);
  await (await snapshot.promise).continue();
  await expect(receipt.getByRole('img', { name: 'Ring snapshot' })).toHaveJSProperty('naturalWidth', 320);
  await expect(page.locator('#doorstep-video')).toHaveJSProperty('paused', true);
});

test('parked evidence stays accessible and feedback is reversible on a phone', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'chromium-desktop', 'One reviewer edits the shared evidence');
  await page.setViewportSize({ width: 360, height: 800 });
  await signIn(page);
  await page.goto('/events');
  await expect(page.locator('.activity-card')).toHaveCount(2);
  await expect(page.locator('#events-gallery')).not.toContainText('Bicycle');
  await page.locator('#events-filter-toggle').click();
  await page.getByRole('button', { name: 'Low priority' }).click();
  await expect(page.locator('.activity-card')).toHaveCount(1);
  await page.locator('#apply-filters').click();
  await page.locator('.activity-card').click();
  const mark = page.getByRole('button', {name:'Mark Bicycle as a false positive'});
  await mark.click();
  const undo = page.getByRole('button', {name:'Undo false positive for Bicycle'});
  await expect(undo).toBeVisible();
  await page.reload();
  await expect(undo).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
  await undo.click();
  await expect(mark).toBeVisible();
  await page.getByRole('link', {name:'Back to Activity'}).click();
  await expect(page).toHaveURL(/category=detection/);
  await expect(page.locator('.activity-card')).toContainText('Bicycle');
});
