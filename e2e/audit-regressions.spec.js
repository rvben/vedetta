const { test, expect } = require('@playwright/test');
const { mockApplication } = require('./support/application-fixtures.cjs');
test.use({ serviceWorkers: 'block' });
test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mockApplication(page);
});

test('notification deep links reveal the correct settings panel', async ({ page }) => {
  await page.goto('/settings#notifications-card');
  await expect(page.locator('#notifications-card')).toBeVisible();
  await expect(page.locator('.settings-panel[data-section="system"]')).toBeHidden();
  await expect(page.locator('.settings-tab[data-section="connections"]')).toHaveAttribute('aria-current', 'page');
});

test('doorbell search keeps a compact height on desktop', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/doorbell');
  const search = page.locator('.events-toolbar .search-wrap');
  await expect(search).toBeVisible();
  expect((await search.boundingBox()).height).toBeLessThanOrEqual(60);
});

test('timeline time labels remain inside a narrow strip near its edges', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 700 });
  await page.goto('/camera?name=front_door');
  await page.evaluate(() => {
    timelineWin = { start: 0, end: 3750 };
    renderAxisLabels();
  });
  const labels = page.locator('#timeline-labels');
  await expect(labels.locator('span')).not.toHaveCount(0);
  expect(await labels.evaluate(strip => {
    const bounds = strip.getBoundingClientRect();
    return [...strip.children].every(label => {
      const rect = label.getBoundingClientRect();
      return rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1;
    });
  })).toBe(true);
});

test('saved object threshold is exact and restores after a failed save', async ({ page }) => {
  await page.goto('/objects');
  const slider = page.locator('#thresh-1');
  await expect(slider).toHaveValue('0.72');
  await expect(slider).toHaveAttribute('aria-valuetext', '72%');
  await page.route('**/api/objects/1', route => route.fulfill({ status: 503, json: { error: 'temporarily unavailable' } }));
  await slider.focus();
  await slider.press('ArrowRight');
  await expect(page.locator('#toasts')).toContainText('Previous value restored');
  await expect(slider).toHaveValue('0.72');
  await expect(slider).toHaveAttribute('aria-valuetext', '72%');
  await expect(slider).toBeEnabled();
});

test('phone recordings put the selected day before the optional calendar', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/recordings?date=2026-08-13');
  await expect(page.locator('#recordings-date')).toHaveValue('2026-08-13');
  await expect(page.locator('#recordings-calendar')).not.toHaveAttribute('open');
  await expect(page.locator('#camera-cards .rec-camera-card')).toBeVisible();
  await page.locator('#recordings-date').fill('2026-08-14');
  await page.locator('#recordings-date').dispatchEvent('change');
  await expect(page).toHaveURL(/date=2026-08-14/);
  await page.reload();
  await expect(page.locator('#recordings-date')).toHaveValue('2026-08-14');
});

test('calendar advances one month from January 31', async ({ page }) => {
  await page.goto('/recordings?date=2026-01-31');
  await expect(page.locator('#recordings-date')).toHaveValue('2026-01-31');
  await page.locator('#recordings-calendar').evaluate(element => { element.open = true; });
  await page.getByRole('button', { name: 'Next month' }).click();
  await expect(page.locator('#calendar-month')).toHaveText('February 2026');
});

test('doorbell answer explains unavailable media, retries, and ends safely', async ({ page }) => {
  await page.addInitScript(() => {
    window.RTCPeerConnection = class { constructor() { throw new Error('transport unavailable'); } };
    HTMLMediaElement.prototype.play = () => Promise.reject(new Error('media unavailable'));
  });
  await page.goto('/doorbell-answer?camera=front_door');
  await expect(page.locator('#doorstep-error')).toBeVisible();
  await expect(page.locator('#doorstep-talk')).toBeDisabled();
  await expect(page.locator('#doorstep-listen')).toBeDisabled();
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('#doorstep-error')).toBeVisible();
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Conversation ended' })).toBeVisible();
  await page.keyboard.press('Shift+Tab');
  await expect(page.locator('#doorstep-retry')).not.toBeFocused();
  await expect(page.getByRole('link', { name: 'Back to cameras' })).toBeVisible();
});


test('a selected recording date loads even when calendar lookup fails', async ({ page }) => {
  await page.route('**/api/recordings/calendar**', route => route.fulfill({ status: 503, json: { error: 'unavailable' } }));
  await page.goto('/recordings?date=2026-08-13');
  await expect(page.locator('#calendar-error')).toContainText('Could not load the recording calendar');
  await expect(page.locator('#day-summary')).toContainText('August 13, 2026');
  await page.locator('#recordings-date').fill('2026-08-14');
  await page.locator('#recordings-date').dispatchEvent('change');
  await expect(page.locator('#day-summary')).toContainText('August 14, 2026');
});

test('a recording pause with free space does not report a full disk', async ({ page }) => {
  let low = false;
  await page.route('**/api/health', route => route.fulfill({ json: {
    status: 'degraded', checks: { storage: { recording_paused: true, disk_low: low, disk_available: low ? '10 MB' : '50 GB' } },
  } }));
  await page.route('**/api/storage', route => route.fulfill({ json: {
    recording_paused: true, recording: { root: '/recordings', disk_available: 50000000000 }, cameras: [],
  } }));
  await page.goto('/storage');
  const global = page.locator('#disk-warning');
  const local = page.locator('#recording-paused-banner');
  await expect(global).toContainText('Recording paused');
  await expect(global).not.toContainText(/disk full|critically low/i);
  await expect(local).toBeHidden();
  low = true;
  await page.reload();
  await expect(global).toContainText('critically low (10 MB free)');
  await expect(local).toBeHidden();

  // The storage response can arrive without a matching health check.
  await page.route('**/api/health', route => route.fulfill({ json: { checks: {} } }));
  await page.reload();
  await expect(local).toBeVisible();
  await expect(local).toContainText('Recording paused');
  await expect(local).not.toContainText(/disk full|critically low/i);
});

test('names announced on the network are shown as text', async ({ page }) => {
  const name = '<iframe srcdoc="<b>x</b>"></iframe>';
  await page.route('**/api/settings/mqtt/discover', route => route.fulfill({ json: { brokers: [{ name, host: '192.0.2.5', port: 1884 }] } }));
  await page.goto('/settings#connections');
  await page.locator('#mqtt-discover-btn').click();
  const results = page.locator('#mqtt-discover-results');
  await expect(results).toContainText(name);
  await expect(results.locator('iframe')).toHaveCount(0);
  await results.getByRole('button').click();
  await expect(page.locator('#mqtt-host')).toHaveValue('192.0.2.5');
  await expect(page.locator('#mqtt-port')).toHaveValue('1884');
});

test('setup records the full stream and watches the small one', async ({ page }) => {
  const main = 'rtsp://192.0.2.7/main', sub = 'rtsp://192.0.2.7/sub';
  const replies = {
    '/api/setup/status': { status: 'setup', admin_configured: true, setup_code_valid: true },
    '/api/setup/codecs/openh264': { available: true },
    '/api/discover': { cameras: [{ ip: '192.0.2.7', name: 'Porch' }] },
    '/api/discover/probe': { results: [{ ip: '192.0.2.7', status: 'ok', streams: [{ url: main, resolution: 'main' }, { url: sub, resolution: 'sub' }] }] },
  };
  for (const [path, json] of Object.entries(replies)) await page.route('**' + path, route => route.fulfill({ json }));
  const added = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/api/cameras');
  await page.goto('/setup');
  await page.locator('#cam-username').fill('viewer');
  await page.locator('#cam-password').fill('secret');
  await page.locator('#test-creds').click();
  await expect(page.locator('.camera-probe-status.ok')).toBeVisible();
  await page.locator('#add-cameras').click();
  expect((await added).postDataJSON().cameras).toEqual([{ name: 'Porch', url: sub, record_url: main }]);
});

test('setup says which cameras Vedetta cannot record', async ({ page }) => {
  const sub = 'rtsp://192.0.2.7/sub';
  const replies = {
    '/api/setup/status': { status: 'setup', admin_configured: true, setup_code_valid: true },
    '/api/setup/codecs/openh264': { available: true },
    '/api/discover': { cameras: [{ ip: '192.0.2.7', name: 'Porch' }, { ip: '192.0.2.8', name: 'Drive' }] },
    '/api/discover/probe': { results: [
      { ip: '192.0.2.7', status: 'ok', warning: 'The main stream is not H.264.', streams: [{ url: sub, resolution: 'sub' }] },
      { ip: '192.0.2.8', status: 'error', error: 'this camera sends no H.264 video' },
    ] },
  };
  for (const [path, json] of Object.entries(replies)) await page.route('**' + path, route => route.fulfill({ json }));
  const added = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/api/cameras');
  await page.goto('/setup');
  await page.locator('#cam-username').fill('viewer');
  await page.locator('#cam-password').fill('secret');
  await page.locator('#test-creds').click();
  await expect(page.locator('#cam-card-0')).toContainText('The main stream is not H.264.');
  await expect(page.locator('#cam-card-1')).toContainText('This camera sends no H.264 video.');
  await page.locator('#add-cameras').click();
  expect((await added).postDataJSON().cameras).toEqual([{ name: 'Porch', url: sub, record_url: sub }]);
});

test('identifying someone offers the people already known', async ({ page }) => {
  await page.goto('/people');
  await expect(page.locator('#people-grid')).toContainText('8 faces');
  await page.getByRole('button', { name: /^Identify (face|person) from/ }).first().click();
  await expect(page.locator('#id-modal')).toBeVisible();
  await expect(page.locator('#id-modal-results')).toContainText('Ruben');
});
