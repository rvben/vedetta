const { test, expect } = require('@playwright/test');
const { mockApplication } = require('./support/application-fixtures.cjs');
test.use({ serviceWorkers: 'block' });

test.beforeEach(async ({ page }) => {
  await mockApplication(page);
});

test('changing an address invalidates the camera check, including an outstanding check', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => showAddManual());
  await page.fill('#addcam-name', 'entrance');
  await page.fill('#addcam-url', 'rtsp://camera.local/main');
  let finish;
  const gate = new Promise(resolve => { finish = resolve; });
  await page.route('**/api/cameras/test-rtsp', async route => {
    await gate;
    await route.fulfill({ json: { ok: true, width: 1280, height: 720, codec: 'H264' } });
  });
  const request = page.waitForRequest('**/api/cameras/test-rtsp');
  await page.getByRole('button', { name: 'Verify', exact: true }).click();
  await request;
  await page.fill('#addcam-url', 'rtsp://camera.local/other');
  const response = page.waitForResponse('**/api/cameras/test-rtsp');
  finish();
  await response;
  await expect(page.locator('#addcam-verify')).toContainText('Verify the connection');
  await expect(page.locator('#addcam-save')).toBeDisabled();
  await page.getByRole('button', { name: 'Verify', exact: true }).click();
  await expect(page.locator('#addcam-save')).toBeEnabled();
  await page.fill('#addcam-recurl', 'rtsp://camera.local/record');
  await expect(page.locator('#addcam-save')).toBeDisabled();
});

test('a camera added by hand is saved only when both of its addresses work', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => showAddManual());
  await page.fill('#addcam-name', 'entrance');
  await page.fill('#addcam-url', 'rtsp://camera.local/sub');
  await page.fill('#addcam-recurl', 'rtsp://camera.local/main');
  let refused = 'rtsp://camera.local/main';
  await page.route('**/api/cameras/test-rtsp', async route => {
    const { url } = route.request().postDataJSON();
    if (url === refused) return route.fulfill({ json: { ok: false, error: 'this stream is H.265' } });
    const size = url.endsWith('/main') ? { width: 2560, height: 1440 } : { width: 640, height: 360 };
    return route.fulfill({ json: { ok: true, codec: 'H264', ...size } });
  });
  const verify = page.getByRole('button', { name: 'Verify', exact: true });
  await verify.click();
  await expect(page.locator('#addcam-verify')).toHaveText('Record URL: this stream is H.265');
  await expect(page.locator('#addcam-save')).toBeDisabled();
  refused = 'rtsp://camera.local/sub';
  await verify.click();
  await expect(page.locator('#addcam-verify')).toHaveText('RTSP URL: this stream is H.265');
  await expect(page.locator('#addcam-save')).toBeDisabled();
  refused = '';
  await verify.click();
  await expect(page.locator('#addcam-verify')).toContainText('2560\xd71440');
  await expect(page.locator('#addcam-save')).toBeEnabled();
  await expect(page.locator('#addcam-rw')).toHaveValue('2560');
});

test('filtering shortcuts preserves navigation and Escape restores focus', async ({ page }) => {
  await page.goto('/');
  await page.locator('#shortcut-trigger').click();
  const search = page.getByRole('searchbox', { name: 'Find a command' });
  await search.fill('fullscreen');
  await expect(page.locator('.shortcut-row:visible')).toHaveCount(1);
  await search.press('Escape');
  await expect(page.locator('#shortcut-modal')).toBeHidden();
  await expect(page.locator('#shortcut-trigger')).toBeFocused();
});

test.describe('recording clock', () => {
  test.use({ timezoneId: 'Europe/Amsterdam' });
  test('the repeated autumn hour occupies two distinct hours on a 25 hour day', async ({ page }) => {
    await page.goto('/recordings');
    await page.waitForLoadState('networkidle');
    await page.evaluate(() => renderRecordingsSummary({
      cameras: [{ name: 'entrance', total_bytes: 300, segments: [
        { start_time: '2026-10-25T02:00:00+02:00', end_time: '2026-10-25T03:00:00+01:00', size_bytes: 300 }
      ] }], total_bytes: 300
    }, new Date(2026, 9, 25)));
    await expect(page.locator('.rec-coverage-fill')).toHaveCSS('width', /px/);
    const fill = await page.locator('.rec-coverage-fill').boundingBox();
    const bar = await page.locator('.rec-coverage-bar').boundingBox();
    expect(fill.width / bar.width).toBeCloseTo(2 / 25, 2);
    await expect(page.locator('.rec-segments-toggle')).toContainText('2h');
  });
});

test('editing one polygon corner preserves every other coordinate and supports cancel', async ({ page }) => {
  const points = [[0.15031, 0.21], [0.91345, 0.23], [0.64, 0.91]];
  await page.route('**/api/cameras/front_door/zones', route => route.fulfill({
    json: { items: [{ name: 'Entry', enabled: true, points, labels: ['person'] }] }
  }));
  let saved;
  await page.route('**/api/cameras/front_door/zones/Entry', route => {
    saved = route.request().postDataJSON();
    return route.fulfill({ json: { status: 'ok' } });
  });
  await page.goto('/camera?name=front_door#zones');
  await expect(page.locator('polygon.zone-rect')).toHaveCount(1);
  await page.evaluate(() => zoneSelect('Entry'));
  const handles = page.locator('.zone-handle');
  await expect(handles).toHaveCount(3);
  await handles.first().press('ArrowRight');
  await page.locator('#zone-form').getByText('Cancel', { exact: true }).click();
  await expect(handles).toHaveCount(0);
  expect(saved).toBeUndefined();
  await page.evaluate(() => zoneSelect('Entry'));
  await handles.nth(1).press('Shift+ArrowUp');
  await page.locator('#zone-form').getByText('Save', { exact: true }).click();
  await expect.poll(() => saved?.points).toEqual([points[0], [points[1][0], points[1][1] - 0.01], points[2]]);
});

test('the zone form shows and saves the presence delay in seconds', async ({ page }) => {
  const points = [[0, 0.75], [0.62, 0.75], [0.62, 1], [0, 1]];
  await page.route('**/api/cameras/front_door/zones', route => route.fulfill({
    json: { items: [{ name: 'Path', enabled: true, points, labels: ['person'], enter_delay_ms: 0 }] }
  }));
  const saves = [];
  await page.route('**/api/cameras/front_door/zones/Path', route => {
    saves.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: 'ok' } });
  });
  await page.goto('/camera?name=front_door#zones');
  await expect(page.locator('polygon.zone-rect')).toHaveCount(1);
  await page.evaluate(() => zoneSelect('Path'));
  const delay = page.locator('#zone-enter-delay');
  await expect(delay).toHaveValue('0');

  await delay.fill('-1');
  await page.locator('#zone-form').getByText('Save', { exact: true }).click();
  await expect(page.getByText('Presence delay must be between 0 and 60 seconds')).toBeVisible();
  expect(saves).toHaveLength(0);

  await delay.fill('1.5');
  await page.locator('#zone-form').getByText('Save', { exact: true }).click();
  await expect.poll(() => saves.length).toBe(1);
  expect(saves[0].enter_delay_ms).toBe(1500);
});

test('a thumbnail change needs confirmation and only submits the chosen reference', async ({ page }) => {
  const writes = [];
  await page.route('**/api/objects/1/references', route => route.fulfill({ json: { items: [{ id: 8 }] } }));
  await page.route('**/api/objects/1/thumbnail', route => {
    writes.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: 'ok' } });
  });
  await page.goto('/objects');
  const picker = page.locator('#thumb-picker-modal');
  const open = page.getByRole('button', { name: 'Change thumbnail' });
  await open.click();
  await picker.locator('.thumb-picker-item').click();
  await picker.getByText('Cancel').click();
  expect(writes).toEqual([]);
  await open.click();
  await expect(picker.getByText('Use thumbnail')).toBeDisabled();
  await picker.locator('.thumb-picker-item').click();
  await picker.getByText('Use thumbnail').click();
  await expect(picker).toBeHidden();
  expect(writes).toEqual([{ reference_id: 8 }]);
});

test('reviewing two faces from the same scene keeps both individual decisions', async ({ page }) => {
  await page.route('**/api/faces/unmatched*', route => route.fulfill({ json: {
    items: [7, 9].map(id => ({ id, event_id: 'event-4', camera: 'front_door', timestamp: '2026-10-25T12:15:00Z' }))
  } }));
  await page.goto('/people');
  await expect(page.locator('#unmatched-grid .unid-card')).toHaveCount(2);
  await expect(page.locator('#unidentified-grid .unid-card')).toHaveCount(0);
  await page.locator('#unmatched-grid .unid-card').last().click();
  await expect(page.locator('#assign-modal')).toBeVisible();
  await expect(page.locator('#assign-people-list button')).toHaveAttribute('data-action-click', /^assignFace\(9,/);
});

test('maintenance and credentials remain reachable on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/settings#password-card');
  await expect(page.locator('#password-form')).toBeVisible();
  await page.getByLabel('System section', { exact: true }).selectOption({ label: 'Maintenance' });
  await expect(page.locator('#free-space-btn')).toBeVisible();
  await expect(page.locator('#usage-panel')).toBeHidden();
  await page.getByLabel('System section', { exact: true }).selectOption({ label: 'Storage' });
  await expect(page.locator('#usage-panel')).toBeVisible();
  await expect(page.locator('#run-cleanup-btn')).toBeHidden();
});

test('returning from saved Birdseye restarts the camera grid refresh', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('vedetta-view', 'birdseye'));
  await page.goto('/');
  await expect(page.locator('#camera-grid .cam-card').first()).toBeAttached();
  await expect(page.locator('#birdseye-grid')).toBeVisible();
  await page.locator('#btn-grid-view').click();
  expect(await page.evaluate(() => gridSnapshotInterval !== null)).toBe(true);
});

test('a late response cannot relabel the next face in review', async ({ page }) => {
  await page.route('**/api/faces/unmatched*', route => route.fulfill({ json: {
    items: [7, 9].map(id => ({ id, event_id: 'photo-' + id, camera: 'front_door', timestamp: '2026-10-25T12:15:00Z' }))
  } }));
  let first;
  const waiting = new Promise(resolve => { first = resolve; });
  await page.route('**/api/events/photo-7', route => { first(route); });
  await page.route('**/api/events/photo-9', route => route.fulfill({ json: {
    camera: 'second', timestamp: '2026-10-25T12:15:00Z', score: 0.9
  } }));
  await page.goto('/people');
  await page.locator('#unmatched-grid .unid-card').first().click();
  const late = await waiting;
  await page.evaluate(() => idModalNext());
  const label = page.locator('#id-modal-meta');
  await expect(label).toContainText('second');
  const response = page.waitForResponse('**/api/events/photo-7');
  await late.fulfill({ json: { camera: 'first', timestamp: '2026-10-25T12:10:00Z', score: 0.8 } });
  await (await response).finished();
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  expect(await label.textContent()).toContain('second');
});

test('native recording links follow the capture time across a gap', async ({ page }) => {
  await page.goto('/recordings');
  const start = '2026-06-10T12:00:00.000Z';
  await page.route('**/playback.m3u8*', route => route.fulfill({ contentType: 'application/vnd.apple.mpegurl',
    body: '#EXTM3U\n#EXT-X-PROGRAM-DATE-TIME:' + start + '\n#EXTINF:2,\nfirst\n#EXT-X-DISCONTINUITY\n#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:58:00.000Z\n#EXTINF:2,\nsecond\n#EXT-X-ENDLIST'
  }));
  await page.evaluate(start => {
    window.Hls = undefined;
    HTMLVideoElement.prototype.canPlayType = () => 'probably';
    HTMLVideoElement.prototype.getStartDate = () => new Date(start);
    openInlinePlayer('front_door', start);
    const video = document.querySelector('#inline-player-video');
    Object.defineProperty(video, 'currentTime', { value: 3 });
    video.dispatchEvent(new Event('timeupdate'));
  }, start);
  await expect(page.locator('#inline-player-open-cam')).toHaveAttribute('href', /12%3A58%3A01\.000Z/, { timeout: 3000 });
});

test('a pending Birdseye snapshot retains the time of its own refresh', async ({ page }) => {
  await page.goto('/');
  let seen = '2026-10-25T10:00:00Z';
  await page.route('**/api/cameras', route => route.fulfill({ json: {
    items: [{ name: 'porch', online: true, last_seen: seen },
      ...(seen.includes('11:00') ? [{ name: 'yard', online: true, last_seen: seen }] : [])]
  } }));
  let hold;
  const waiting = new Promise(resolve => { hold = resolve; });
  await page.route('**/porch/snapshot*', route => { hold(route); });
  await page.locator('#btn-birdseye-view').click();
  const first = await waiting;
  await page.evaluate(() => stopBirdseye());
  seen = '2026-10-25T11:00:00Z';
  await page.evaluate(() => refreshBirdseye());
  await expect(page.locator('#birdseye-yard')).toBeVisible();
  await first.fallback();
  const original = await page.evaluate(() => dateTimeLabel(new Date('2026-10-25T10:00:00Z')));
  await expect(page.locator('#birdseye-porch .birdseye-state')).toContainText(original, { timeout: 2500 });
});

test('seven cameras fill the wall and Birdseye without clipping older timestamps', async ({ page }) => {
  const cameras = Array.from({ length: 7 }, (_, i) => ({ name: 'camera_' + i, online: i < 4 }));
  await page.route('**/api/cameras', route => route.fulfill({ json: { items: cameras } }));
  await page.route('**/partials/camera-grid', route => route.fulfill({ contentType: 'text/html',
    body: cameras.map(c => `<div class="cam-card" data-camera-name="${c.name}">
      <div class="cam-preview"><button class="cam-pin"></button></div>
      <div class="cam-footer"><span class="cam-name">Entrance</span>
      <span class="cam-recency"><span class="cam-last-seen">No signal since Nov 29, 18:33</span></span></div></div>`).join('')
  }));
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const gap = async selector => page.locator(selector).evaluate(grid => {
    const end = grid.lastElementChild.getBoundingClientRect();
    return Math.abs(grid.getBoundingClientRect().right - end.right);
  });
  await expect(page.locator('.cam-card')).toHaveCount(7);
  expect.soft(await gap('#camera-grid')).toBeLessThan(2);
  await page.locator('#btn-birdseye-view').click();
  await expect(page.locator('.birdseye-cell')).toHaveCount(7);
  expect.soft(await gap('#birdseye-grid')).toBeLessThan(2);
  await page.locator('#btn-grid-view').click();
  for (const width of [320, 390, 1024]) {
    await page.setViewportSize({ width, height: 800 });
    const caption = page.locator('.cam-footer').last();
    await caption.locator('.cam-last-seen').evaluate(el => { el.textContent = 'No signal since Nov 29, 18:33'; });
    expect.soft(await caption.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThan(2);
  }
});

test('missing reference images cannot be selected as object thumbnails', async ({ page }) => {
  await page.route('**/api/objects/1/references', route => route.fulfill({ json: { items: [{ id: 8 }, { id: 9 }] } }));
  await page.route('**/api/objects/1/crop?ref=8', route => route.fulfill({ status: 404 }));
  await page.goto('/objects');
  await page.getByRole('button', { name: 'Change thumbnail' }).click();
  const picker = page.locator('#thumb-picker-modal');
  const missing = picker.locator('[data-reference="8"]');
  await expect(missing).toContainText('Unavailable', { timeout: 2000 });
  await expect(missing).toBeDisabled();
  await expect(picker.getByText('Use thumbnail')).toBeDisabled();
  await picker.locator('[data-reference="9"]').click();
  await expect(picker.getByText('Use thumbnail')).toBeEnabled();
});

test('the total event count labels the history link and never the live tab', async ({ page }) => {
  await page.route('**/partials/events-gallery?*', route => route.fulfill({
    contentType: 'text/html', headers: { 'X-Total-Count': '4549' }, body: '<div class="event-card">Person</div>'
  }));
  await page.goto('/camera?name=front_door');
  await expect(page.locator('#camera-events-viewall')).toContainText('4,549', { timeout: 2500 });
  await expect(page.locator('#camera-tab-events')).toHaveText('Monitor');
});

test('health explains unavailable cry recognition and recording audio without blaming storage', async ({ page }) => {
  let recovered = false;
  await page.route('**/api/health', route => route.fulfill({ json: recovered ? { status: 'ok', checks: {} } : {
    status: 'degraded', checks: {
      storage: { disk_low: false, recording_paused: false, projection: { status: 'ok' } },
      cry_recognition: {
        north_room: { state: 'unavailable', reason: 'Camera audio disconnected' },
        south_room: { state: 'listening' }
      },
      recording_audio_errors: { front_door: 'Audio codec unavailable' }
    }
  } }));
  await page.goto('/settings');
  await expect(page.locator('#conn-label')).toHaveText('Degraded');
  await page.locator('.conn-status').click();
  const popover = page.locator('#health-detail-popover');
  await expect(popover).toContainText('Camera audio disconnected', { timeout: 2000 });
  for (const list of [popover, page.locator('#system-issues')]) {
    await expect(list).toContainText('North Room');
    await expect(list).toContainText('Front Door');
    await expect(list).toContainText('Audio codec unavailable');
    await expect(list).not.toContainText('South Room');
    await expect(list).not.toContainText('storage');
  }
  await page.keyboard.press('Escape');
  await expect(popover).toHaveCount(0);
  await expect(page.locator('.conn-status')).toBeFocused();
  await page.keyboard.press('Enter');
  recovered = true;
  await popover.getByText('Refresh').click();
  await expect(page.locator('#conn-label')).toHaveText('Connected');
  await expect(page.locator('#system-issues')).toBeHidden();
});

test('quick navigation searches destinations and cameras without taking over text input', async ({ page }) => {
  await page.goto('/settings');
  await page.keyboard.press('Control+k');
  const search = page.getByRole('searchbox', { name: 'Find a command' });
  await expect(search).toBeFocused();
  await search.fill('doorbell');
  await search.press('Enter');
  await expect(page).toHaveURL(/doorbell$/);
  await expect(page.locator('#shortcut-trigger')).toBeAttached();
  await page.keyboard.press('Meta+k');
  await search.fill('front door');
  await expect(page.locator('.shortcut-row:visible')).toHaveCount(1);
  await search.press('Enter');
  await expect(page).toHaveURL(/camera\?name=front_door$/);
  await expect(page.locator('#shortcut-trigger')).toBeAttached();
  await page.keyboard.press('?');
  await search.press(']');
  await expect(search).toHaveValue(']');
  await search.press('Escape');
  await expect(page.locator('#shortcut-modal')).toBeHidden();
});

test('camera shortcuts skip unavailable streams and respect browser shortcuts', async ({ page }) => {
  await page.route('**/api/cameras', route => route.fulfill({ json: { items: [
    { name: 'west', online: true }, { name: 'front_door', online: true },
    { name: 'garage', sleeping: true }, { name: 'east', online: true },
  ] } }));
  await page.goto('/camera?name=front_door');
  await expect(page.locator('#camera-links a')).toHaveCount(3);
  await page.keyboard.press('Control+f');
  expect(await page.evaluate(() => !!document.fullscreenElement)).toBe(false);
  await page.keyboard.press(']');
  await expect(page).toHaveURL(/name=east$/);
  await expect(page.locator('#camera-links a')).toHaveCount(3);
  // Some keyboard layouts produce brackets only with Option or AltGr.
  await page.locator('body').dispatchEvent('keydown', { key: '[', altKey: true });
  await expect(page).toHaveURL(/name=front_door$/);
});

test('camera swipe ignores vertical scrolling, controls and cancelled gestures', async ({ page }) => {
  await page.route('**/api/cameras', route => route.fulfill({ json: { items: [
    { name: 'front_door', online: true }, { name: 'east', online: true },
  ] } }));
  await page.goto('/camera?name=front_door');
  await expect(page.locator('#camera-links a')).toHaveCount(1);
  async function swipe(selector, y, cancel = false) {
    await page.locator(selector).evaluate((target, { y, cancel }) => {
      for (const [type, x, top] of [['touchstart', 210, 80], [cancel ? 'touchcancel' : 'touchend', 90, y]]) {
        const point = { clientX: x, clientY: top };
        const event = new Event(type, { bubbles: true });
        target.dispatchEvent(Object.assign(event, { touches: type === 'touchstart' ? [point] : [], changedTouches: [point] }));
      }
    }, { y, cancel });
  }
  await swipe('#live-viewport', 230);
  await swipe('#video-controls', 80);
  await swipe('#live-viewport', 80, true);
  await expect(page).toHaveURL(/name=front_door$/);
  await swipe('#live-viewport', 86);
  await expect(page).toHaveURL(/name=east$/);
});

test('arrow navigation in the command dialog never moves the camera', async ({ page }) => {
  let lists = 0;
  await page.route('**/api/cameras/front_door', route => route.fulfill({ json: {
    name: 'front_door', ptz: true, online: false, sleeping: true,
  } }));
  await page.route('**/api/cameras', route => {
    lists++;
    return route.fulfill({ json: { items: [{ name: 'front_door', ptz: true }, { name: 'garden' }] } });
  });
  await page.goto('/camera?name=front_door');
  await expect(page.locator('#ptz-controls')).not.toHaveClass(/hidden/);
  await expect(page.locator('#camera-links a')).toHaveCount(1);
  expect(lists).toBe(1);
  await page.evaluate(() => {
    const original = window.fetch;
    window.commands = [];
    window.fetch = (url, opts) => {
      if (String(url).endsWith('/ptz')) window.commands.push(JSON.parse(opts.body).action);
      return original(url, opts);
    };
  });
  await page.keyboard.press('Control+k');
  await expect(page.locator('#command-search')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('#shortcut-modal a[href="/events"]')).toBeFocused();
  expect(await page.evaluate(() => window.commands)).toEqual([]);
  await page.keyboard.press('Escape');
  await expect(page.locator('#shortcut-modal')).toBeHidden();
  await page.locator('#shortcut-trigger').focus();
  await page.keyboard.press('ArrowDown');
  expect(await page.evaluate(() => window.commands)).toEqual([]);
  await page.locator('#camera-tools-toggle').click();
  await expect(page.locator('#ptz-controls')).toBeVisible();
  await page.keyboard.press('ArrowDown');
  expect(await page.evaluate(() => window.commands)).toEqual(['move', 'stop']);
});

test('Escape immediately releases search focus for the next camera shortcut', async ({ page }) => {
  await page.route('**/api/cameras', route => route.fulfill({ json: { items: [
    { name: 'front_door', online: true }, { name: 'east', online: true },
  ] } }));
  await page.goto('/camera?name=front_door');
  await expect(page.locator('#camera-links a')).toHaveCount(1);
  await page.keyboard.press('Control+k');
  await expect(page.locator('#command-search')).toBeFocused();
  // Send both keys within one frame. A delayed blur loses the second key.
  const stuck = await page.evaluate(() => {
    const key = value => document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {
      key: value, bubbles: true, cancelable: true,
    }));
    key('Escape');
    const hiddenFocus = document.querySelector('#shortcut-modal').contains(document.activeElement);
    key(']');
    return hiddenFocus;
  });
  expect(stuck).toBe(false);
  await expect(page).toHaveURL(/name=east$/);
});
