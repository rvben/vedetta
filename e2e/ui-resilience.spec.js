const { test, expect } = require('@playwright/test');

// A service worker registered by one page answers the next page's requests
// itself, out of reach of the routes these tests install.
test.use({ serviceWorkers: 'block' });

function json(route, body, status = 200) {
  return route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
}

test('settings sections fail independently and retry in place', async ({ page }) => {
  let mqttFails = true;

  await page.route('**/partials/**', route => route.fulfill({
    contentType: 'text/html',
    body: '<div class="sys-card-body">System ready</div>',
  }));
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/settings/mqtt') {
      return mqttFails
        ? json(route, { error: 'temporarily unavailable' }, 503)
        : json(route, { enabled: true, host: 'broker.local', port: 1883, topic: 'vedetta', status: 'connected' });
    }
    if (path === '/api/updates/status') return json(route, { current: 'v1', latest: 'v1' });
    if (path === '/api/settings/recording') return json(route, { continuous: true, retain_days: 14, event_retain_days: 30, segment_length: '10m0s' });
    if (path === '/api/settings/detect') return json(route, { score_threshold: 0.65, labels: ['person'] });
    if (path === '/api/auth/info') return json(route, { auth_method: 'builtin' });
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/settings');

  const section = page.getByLabel('System section', { exact: true });
  if (await section.isVisible()) {
    await section.selectOption({ label: 'Connections' });
  } else {
    await page.getByRole('link', { name: 'Connections', exact: true }).click();
  }
  const error = page.getByRole('alert').filter({ hasText: 'Could not load MQTT settings.' });
  await expect(error).toBeVisible();
  await expect(page.locator('#rec-retain')).toHaveValue('14');
  await expect(page.locator('#detect-threshold')).toHaveValue('0.65');

  mqttFails = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('#mqtt-host')).toHaveValue('broker.local');
  await expect(error).toHaveCount(0);
});

test('storage replaces a failed first load with a recoverable state', async ({ page }) => {
  let storageFails = true;
  let auditFails = true;
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/storage') {
      if (storageFails) return json(route, { error: 'temporarily unavailable' }, 503);
      return json(route, {
        recording_paused: false,
        recording: { used_bytes: 1073741824, disk_available: 3221225472 },
        snapshots: { used_bytes: 0, disk_available: 3221225472, same_filesystem_as_recording: true },
        cameras: [],
        recompression: { enabled: false },
      });
    }
    if (path === '/api/storage/audit') {
      return auditFails ? json(route, { error: 'temporarily unavailable' }, 503) : json(route, []);
    }
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });
  await page.route('**/partials/**', route => route.fulfill({ contentType: 'text/html', body: '' }));

  await page.goto('/storage');

  const error = page.getByRole('alert').filter({ hasText: 'Could not load storage' });
  await expect(error).toBeVisible();
  await expect(page.getByText('Storage data is temporarily unavailable.')).toBeVisible();
  await expect(page.locator('.skeleton')).toHaveCount(0);

  storageFails = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('#summary')).toContainText('1.0 GB');
  await expect(error).toHaveCount(0);

  storageFails = true;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  const stale = page.getByRole('status').filter({ hasText: 'Showing the last successful storage reading.' });
  await expect(stale).toBeVisible();
  await expect(page.locator('#summary')).toContainText('1.0 GB');
  storageFails = false;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(stale).toBeHidden();

  // Delay an older failure until a newer request has already succeeded.
  let release;
  const held = new Promise(resolve => { release = resolve; });
  let started;
  const pending = new Promise(resolve => { started = resolve; });
  await page.route('**/api/storage', async route => {
    started();
    await held;
    return json(route, { error: 'temporarily unavailable' }, 500);
  }, { times: 1 });
  const older = page.evaluate(() => window.loadSummary());
  await pending;
  await page.evaluate(() => window.loadSummary());
  release();
  await older;
  await expect(stale).toBeHidden();

  const auditError = page.getByRole('alert').filter({ hasText: 'Could not load recent activity.' });
  await auditError.getByRole('button', { name: 'Try again' }).click();
  await expect(auditError.getByRole('button', { name: 'Try again' })).toBeEnabled();
  auditFails = false;
  await auditError.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('No storage activity recorded yet.')).toBeVisible();
});

test('camera start and stop actions prevent duplicates and report failures', async ({ page }) => {
  let stopRequests = 0;
  await page.route('**/partials/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/partials/camera-grid') {
      return route.fulfill({
        contentType: 'text/html',
        body: `<div class="cam-card" role="listitem">
          <button class="cam-toggle-btn" aria-label="Stop Front Door"
            data-action-click="event.stopPropagation(); toggleCamera('front_door', false, this)">Stop</button>
        </div>`,
      });
    }
    return route.fulfill({ contentType: 'text/html', body: '' });
  });
  await page.route('**/api/**', async route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/cameras/front_door/stop') {
      stopRequests++;
      await new Promise(resolve => setTimeout(resolve, 100));
      return json(route, { error: 'camera is busy' }, 503);
    }
    if (path === '/api/cameras') return json(route, { items: [] });
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/');
  const stop = page.getByRole('button', { name: 'Stop Front Door' });
  await expect(stop).toBeVisible();
  await stop.evaluate(button => { button.click(); button.click(); });

  await expect(page.getByRole('alert').filter({ hasText: 'Could not stop Front Door: camera is busy' })).toBeVisible();
  await expect(stop).toBeEnabled();
  expect(stopRequests).toBe(1);
});

test('dashboard uses one shared health poll', async ({ page }) => {
  let healthRequests = 0;
  await page.route('**/partials/**', route => route.fulfill({ contentType: 'text/html', body: '' }));
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/health') healthRequests++;
    if (path === '/api/cameras') return json(route, { items: [] });
    return json(route, { status: 'ok', checks: {} });
  });

  await page.goto('/');
  await expect.poll(() => healthRequests).toBe(1);
  await page.waitForTimeout(500);
  expect(healthRequests).toBe(1);
});

test('face history reads split progress lines and rejects incomplete results', async ({ page }) => {
  await page.route('**/api/**', route => json(route, { items: [] }));
  await page.goto('/people');
  await page.evaluate(() => {
    const fetch = window.fetch;
    const first = '{"scanned":20,"faces":0,"new_people":0,"matched":0,"skipped":0,"unreadable":0,"done":false}\n';
    const last = '{"scanned":21,"faces":1,"new_people":1,"matched":0,"skipped":0,"unreadable":1,"done":true}\n';
    const failed = '{"error":"Could not save face results. Try again.","done":false}\n';
    const runs = [[first + last.slice(0, 15), last.slice(15)], [first + last.slice(0, 15)], [], [first], [first, failed]];
    window.fetch = (url, options) => {
      if (url !== '/api/faces/backfill') return fetch(url, options);
      return Promise.resolve(new Response(new ReadableStream({
        start(controller) {
          for (const data of runs.shift()) controller.enqueue(new TextEncoder().encode(data));
          controller.close();
        },
      })));
    };
  });
  const button = page.locator('#backfill-btn');
  const status = page.locator('#backfill-status');
  await button.click();
  await expect(status).toContainText('21 snapshots scanned');
  await expect(status).toContainText('1 face found');
  await expect(status).toContainText('1 new person');
  await expect(status).toContainText('Could not read 1 snapshot.');
  for (let i = 0; i < 3; i++) {
    await button.click();
    await expect(button).toBeEnabled();
    await expect(status).toContainText('Could not read the scan results');
  }
  await button.click();
  await expect(button).toBeEnabled();
  await expect(status).toHaveText('Could not save face results. Try again.');
});

test('people detail reports nested failures and retries in place', async ({ page }) => {
  let facesFail = true;
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/people') return json(route, { items: [{ id: 1, name: 'Alice', face_count: 1, appearance_count: 0 }] });
    if (path === '/api/people/1/faces') {
      return facesFail ? json(route, { error: 'temporarily unavailable' }, 503) : json(route, { items: [] });
    }
    if (path === '/api/people/1/events') return json(route, { items: [] });
    if (path === '/api/faces/unmatched') return json(route, { items: [] });
    if (path === '/api/events') return json(route, { items: [] });
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/people');
  await page.getByRole('button', { name: 'Show faces for Alice' }).click();

  const error = page.getByRole('alert').filter({ hasText: 'Could not load appearances' });
  await expect(error).toBeVisible();
  await expect(page.getByText('No faces or appearances found.')).toHaveCount(0);

  facesFail = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('No faces or appearances found.')).toBeVisible();
  await expect(error).toHaveCount(0);
});

test('tracked object sections distinguish a failed load from no data', async ({ page }) => {
  let referencesFail = true;
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/objects') {
      return json(route, { items: [{ id: 7, name: 'Family bike', label: 'bicycle', match_threshold: 0.65, created_at: '2026-08-14T10:00:00Z' }] });
    }
    if (path === '/api/objects/7/references') {
      return referencesFail ? json(route, { error: 'temporarily unavailable' }, 503) : json(route, { items: [] });
    }
    if (path === '/api/objects/7/sightings') return json(route, { items: [] });
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/objects');

  const error = page.getByRole('alert').filter({ hasText: 'Could not load references' });
  await expect(error).toBeVisible();
  await expect(page.getByText('No reference images.')).toHaveCount(0);

  referencesFail = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('No reference images.')).toBeVisible();
  await expect(error).toHaveCount(0);
});

test('tracked objects never link to a missing source event', async ({ page }) => {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/objects') {
      return json(route, { items: [{ id: 7, name: 'Family bike', label: 'bicycle', match_threshold: 0.65, created_at: '2026-08-14T10:00:00Z' }] });
    }
    if (path === '/api/objects/7/references') return json(route, { items: [] });
    if (path === '/api/objects/7/sightings') {
      return json(route, { items: [
        { id: 1, event_id: 'event-1', camera: 'Garage', similarity: 0.82, timestamp: '2026-08-14T11:00:00Z' },
        { id: 2, event_id: '', camera: 'Garage', similarity: 0.71, timestamp: '2026-07-01T11:00:00Z' },
      ] });
    }
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/objects');

  await expect(page.locator('a[href="/event?id=event-1"]')).toBeVisible();
  await expect(page.locator('a[href="/event?id="]')).toHaveCount(0);
  await expect(page.locator('.object-sighting')).toHaveCount(1);
  await expect(page.getByText('1 earlier sighting, footage no longer stored')).toBeVisible();

  await page.getByRole('button', { name: 'Change thumbnail' }).click();
  const picker = page.getByRole('dialog', { name: 'Choose thumbnail' });
  await expect(picker.locator('.thumb-picker-item')).toHaveCount(1);
  await expect(picker.locator('img[src="/api/events//snapshot"]')).toHaveCount(0);
});

test('recordings calendar and day summary recover independently', async ({ page }) => {
  let calendarFail = true;
  let summaryFail = true;
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/recordings/calendar') {
      return calendarFail ? json(route, { error: 'temporarily unavailable' }, 503) : json(route, { days: [] });
    }
    if (path === '/api/recordings/summary') {
      return summaryFail ? json(route, { error: 'temporarily unavailable' }, 503) : json(route, { cameras: [], total_bytes: 0 });
    }
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/recordings');

  const calendarError = page.getByRole('alert').filter({ hasText: 'Could not load the recording calendar' });
  await expect(calendarError).toBeVisible();
  await expect(page.getByText('Select a date to browse recordings.')).toBeVisible();

  calendarFail = false;
  await calendarError.getByRole('button', { name: 'Try again' }).click();
  await expect(calendarError).toHaveCount(0);

  await page.locator('#calendar-grid .calendar-day[data-day]').first().click();
  const summaryError = page.getByRole('alert').filter({ hasText: 'Could not load recordings' });
  await expect(summaryError).toBeVisible();

  summaryFail = false;
  await summaryError.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText(/No recordings on/)).toBeVisible();
  await expect(summaryError).toHaveCount(0);
});

test('event detail preserves review context while its partial retries', async ({ page }) => {
  let detailFail = true;
  await page.route('**/partials/event/**', route => {
    if (detailFail) return route.fulfill({ status: 503, contentType: 'text/html', body: 'temporarily unavailable' });
    return route.fulfill({
      contentType: 'text/html',
      body: '<article class="event-detail-root" data-event-camera="Front Door" data-event-label="person" data-event-time="Now">Event recovered</article>',
    });
  });
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/event?id=event-1&label=person&range=24h');

  const error = page.getByRole('alert').filter({ hasText: 'Could not load this event' });
  await expect(error).toBeVisible();
  await expect(page).toHaveURL(/label=person&range=24h/);

  detailFail = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('Event recovered')).toBeVisible();
  await expect(error).toHaveCount(0);
});

// A section the page itself declares is requested once by htmx on load and has
// no listener for a later "load" event, so its retry issues the request itself.
for (const section of [
  { page: '/', partial: '/partials/camera-grid', holder: '#camera-grid' },
  { page: '/events', partial: '/partials/activities-gallery', holder: '#events-gallery' },
]) {
  test(`${section.partial} loads again from its retry, however often it fails`, async ({ page }) => {
    let fails = true;
    let requests = 0;
    await page.route('**/partials/**', route => {
      if (new URL(route.request().url()).pathname !== section.partial) {
        return route.fulfill({ contentType: 'text/html', body: '' });
      }
      requests++;
      if (fails) return route.fulfill({ status: 503, contentType: 'text/html', body: 'temporarily unavailable' });
      return route.fulfill({ contentType: 'text/html', body: '<p>Section recovered</p>' });
    });
    await page.route('**/api/**', route => json(route, {}));

    await page.goto(section.page);

    const retry = page.locator(section.holder).getByRole('button', { name: 'Try again' });
    await expect(retry).toBeVisible();
    expect(requests).toBe(1);

    await retry.click();
    await expect.poll(() => requests).toBe(2);
    await expect(retry).toBeEnabled();

    fails = false;
    await retry.click();
    await expect(page.locator(section.holder).getByText('Section recovered')).toBeVisible();
    await expect(retry).toHaveCount(0);
    expect(requests).toBe(3);
  });
}

test('setup separates a failed network scan from a valid empty result', async ({ page }) => {
  let discoveryFails = true;
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    // A caller that already holds this start's setup code, which is what the
    // wizard looks like on a refresh part-way through. Both fields are needed:
    // an account without a valid code means the code has been rotated by a
    // restart, and the page then asks for the new one instead of continuing.
    if (path === '/api/setup/status') return json(route, { status: 'setup', admin_configured: true, setup_code_valid: true });
    if (path === '/api/setup/codecs/openh264') return json(route, { available: true });
    if (path === '/api/discover') {
      return discoveryFails ? json(route, { error: 'network interface unavailable' }, 503) : json(route, { cameras: [] });
    }
    if (path === '/api/setup/complete') return json(route, { error: 'could not persist setup state' }, 503);
    return json(route, {});
  });

  await page.goto('/setup');

  const error = page.getByRole('alert').filter({ hasText: 'Could not scan the network' });
  await expect(error).toBeVisible();
  await expect(page.getByText('No cameras found')).not.toBeVisible();

  discoveryFails = false;
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('No cameras found')).toBeVisible();
  await expect(error).toHaveCount(0);

  await page.getByRole('button', { name: 'Finish setup' }).click();
  await expect(page).toHaveURL(/\/setup/);
  await expect(page.getByRole('alert').filter({ hasText: 'could not persist setup state' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Finish setup' })).toBeEnabled();
});

// Restarting part-way through setup leaves the admin account in place and
// issues a new setup code, so the account-creation call that would normally
// carry a code answers 409 and every other setup call answers 403. Without a
// screen that takes the new code the operator's only way back into the wizard
// is deleting the database, so this covers the whole way back in: recognizing
// the state, rejecting a wrong code, and continuing on the right one.
test('setup asks for the new code after a restart instead of stranding the wizard', async ({ page }) => {
  let codeAccepted = false;
  const submittedCodes = [];

  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/setup/status') {
      return json(route, { status: 'setup', admin_configured: true, setup_code_valid: codeAccepted });
    }
    if (path === '/api/setup/verify') {
      submittedCodes.push(JSON.parse(route.request().postData() || '{}').setup_code);
      if (!codeAccepted) {
        return json(route, { error: 'setup code required: see the one-time code printed in the server log at startup' }, 403);
      }
      return json(route, { status: 'ok' });
    }
    if (path === '/api/setup/codecs/openh264') return json(route, { available: true });
    if (path === '/api/discover') return json(route, { cameras: [] });
    return json(route, {});
  });

  await page.goto('/setup');

  await expect(page.getByRole('heading', { name: 'Enter the current setup code' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Create your account' })).not.toBeVisible();

  await page.locator('#resume-code').fill('wrongcode1');
  await page.locator('#resume-submit').click();
  await expect(page.locator('#code-status')).toContainText('setup code required');
  await expect(page.locator('#resume-submit')).toBeEnabled();
  await expect(page.getByRole('heading', { name: 'Enter the current setup code' })).toBeVisible();

  codeAccepted = true;
  await page.locator('#resume-code').fill('abcd234xyz');
  await page.locator('#resume-submit').click();
  await expect(page.getByText('No cameras found')).toBeVisible();

  // The code reaches the server as typed except for case, which the field
  // normalizes because the log prints it uppercase.
  expect(submittedCodes).toEqual(['WRONGCODE1', 'ABCD234XYZ']);
});

test('authentication screens honor the saved theme without decorative elevation', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('vedetta-theme', 'light'));
  await page.goto('/login');

  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#ffffff');
  await expect(page.locator('.shell')).toHaveCSS('box-shadow', 'none');
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
});

test.describe('recordings day', () => {
  // The page lays a day out in the viewer's zone, so the zone is pinned and
  // the fixtures carry its offset.
  test.use({ timezoneId: 'Europe/Amsterdam' });

test('recordings coverage bar spans the day when the first segment began before midnight', async ({ page }) => {
  const pad = n => String(n).padStart(2, '0');
  const iso = (d, h, m) => new Date(`2026-11-${pad(d)}T${pad(h)}:${pad(m)}:00+01:00`).toISOString();
  const segments = [{ start_time: iso(23, 23, 56), end_time: iso(24, 0, 6), size: 1 }];
  for (let minute = 6; minute < 12 * 60; minute += 10) {
    segments.push({
      start_time: iso(24, Math.floor(minute / 60), minute % 60),
      end_time: iso(24, Math.floor((minute + 10) / 60), (minute + 10) % 60),
      size: 1,
    });
  }
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/recordings/calendar') return json(route, { days: ['2026-11-24'] });
    if (path === '/api/recordings/summary') {
      return json(route, { total_bytes: 72, cameras: [{ name: 'garage', total_bytes: 72, segments }] });
    }
    if (path === '/api/health') return json(route, { status: 'ok', checks: {} });
    return json(route, {});
  });

  await page.goto('/recordings?date=2026-11-24');

  const fill = page.locator('.rec-coverage-fill');
  await expect(fill).toHaveCount(1);
  const geometry = await fill.evaluate(node => ({ left: node.style.left, width: parseFloat(node.style.width) }));
  expect(geometry.left).toBe('0%');
  // The last segment ends at 12:06, which is 726 of the day's 1440 minutes.
  expect(geometry.width).toBeGreaterThan(50.3);
  expect(geometry.width).toBeLessThan(50.5);
  await expect(page.locator('.rec-segments-toggle')).toContainText('12h 6m');
});
});

test('health pill keeps reporting degraded while page fragments load fine', async ({ page }) => {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/health') return json(route, { status: 'degraded', checks: { mqtt: 'disconnected', storage: { used_bytes: null } } });
    return json(route, {});
  });
  await page.route('**/partials/**', route => route.fulfill({ status: 200, contentType: 'text/html', body: '<div class="stat-card">ok</div>' }));

  await page.goto('/');
  const label = page.locator('#conn-label');
  await expect(label).toHaveText('Degraded');
  await page.locator('.conn-status').first().click();
  await expect(page.locator('#health-detail-popover')).toContainText('Storage usage is unavailable.');
  // A fragment request that succeeds marks the link healthy 300 ms later; it
  // must not relabel the degraded system as connected.
  const fragment = page.waitForResponse(response => new URL(response.url()).pathname === '/partials/dashboard-stats');
  await page.evaluate(() => window.reloadPartial(document.querySelector('[hx-get="/partials/dashboard-stats"]')));
  await fragment;
  await page.waitForTimeout(800);
  await expect(label).toHaveText('Degraded');

  // The next page shows the known state before its own first poll answers.
  let answerHealth;
  const healthHeld = new Promise(resolve => { answerHealth = resolve; });
  await page.route('**/api/health', async route => {
    await healthHeld;
    return json(route, { status: 'ok', checks: {} });
  });
  await page.goto('/settings');
  await expect(label).toHaveText('Degraded');
  answerHealth();
  await expect(label).toHaveText('Connected');
});

test('unavailable recognition images retain controls without requesting missing files', async ({ page }) => {
  const requests = [];
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/people') return json(route, { items: [
      { id: 2, name: 'Guest', source_event_id: 'gone', source_snapshot_available: false },
    ] });
    if (path === '/api/objects') return json(route, { items: [
      { id: 7, name: 'Family Bike', label: 'bicycle', crop_available: false, created_at: '2026-08-14T10:00:00Z' },
    ] });
    if (path === '/api/objects/7/references') return json(route, { items: [{ id: 8, crop_available: false }] });
    if (path === '/api/objects/7/sightings') return json(route, { items: [
      { id: 9, event_id: 'kept', snapshot_available: false, similarity: 0.9, timestamp: '2026-08-14T10:00:00Z' },
      { id: 10, event_id: 'present', snapshot_available: true, similarity: 0.9, timestamp: '2026-08-14T11:00:00Z' },
    ] });
    if (path.includes('/crop') || path.endsWith('detection-crop') || path.endsWith('/snapshot')) {
      requests.push(path);
      return route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="50" height="50"/>' });
    }
    return json(route, { items: [] });
  });
  await page.goto('/people');
  await expect(page.locator('#person-thumb-2')).toHaveText('G');
  await page.goto('/objects');
  await expect(page.locator('#thumb-7 .object-thumb-initials')).toHaveText('FB');
  await expect(page.locator('.object-ref.thumb-missing .object-ref-delete')).toHaveCount(1);
  await expect(page.locator('a[href="/event?id=kept"]')).toBeVisible();
  await page.getByRole('button', { name: 'Change thumbnail' }).click();
  const picker = page.getByRole('dialog', { name: 'Choose thumbnail' });
  await expect(picker.locator('.thumb-picker-item')).toHaveCount(1);
  await expect.poll(() => requests.includes('/api/events/present/snapshot')).toBe(true);
  expect([...new Set(requests)]).toEqual(['/api/events/present/snapshot']);
});

test('unmeasured storage is distinct from a full or separate disk', async ({ page }) => {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/health') return json(route, {
      status: 'degraded',
      checks: { storage: { used_bytes: 1024, clip_bytes: null, disk_low: false } },
    });
    if (path === '/api/storage') return json(route, {
      recording: { used_bytes: 1024, disk_available: 0 },
      snapshots: { root: '/snapshots', used_bytes: 0, disk_available: null },
      cameras: [],
    });
    return json(route, {});
  });
  await page.route('**/partials/**', route => route.fulfill({ contentType: 'text/html', body: '' }));
  await page.goto('/storage');
  const summary = page.locator('#summary');
  await expect(summary).toContainText('Snapshots');
  await expect(summary).not.toContainText('Separate disk');
  await expect(summary).not.toContainText('Same disk');
  await expect(page.locator('#storage-subtitle')).toContainText('0 B free');
  await expect(page.locator('#conn-label')).toHaveText('Degraded');
  await page.locator('.conn-status').first().click();
  await expect(page.locator('#health-detail-popover')).toContainText('Clip storage usage is unavailable.');
});

test('daily storage history shows gaps and identifies an empty month', async ({ page }) => {
  const days = Array.from({ length: 30 }, (_, i) => ({
    date: new Date(Date.UTC(2026, 8, i + 1)).toISOString().slice(0, 10), bytes: 0,
  }));
  const idle = { name: 'garage', segment_bytes: 0, clip_bytes: 0, last_7d_bytes: 0, per_day: days };
  const porch = {
    ...idle, name: 'porch', segment_bytes: 3072, last_7d_bytes: 2048,
    per_day: days.map((d, i) => ({ ...d, bytes: i === 0 ? 1024 : i === 29 ? 2048 : 0 })),
  };
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/storage') return json(route, {
      recording: { used_bytes: 3072, disk_available: 4096 },
      cameras: [idle, porch],
    });
    if (path === '/api/storage/audit') return json(route, []);
    return json(route, {});
  });
  await page.route('**/partials/**', route => route.fulfill({ contentType: 'text/html', body: '' }));
  await page.goto('/storage');
  await page.getByText('Daily usage · Garage').click();
  await expect(page.getByText('No recorded segment data in this period.')).toBeVisible();
  await page.getByText('Daily usage · Porch').click();
  const chart = page.getByRole('img', { name: /Daily recording volume, last 30 days/ });
  await expect(chart).toBeVisible();
  await expect(chart.locator('rect[data-date="2026-09-02"]')).toHaveAttribute('height', '0');
  await expect(chart.locator('rect[data-date="2026-09-30"]')).toHaveAttribute('data-bytes', '2048');
});
