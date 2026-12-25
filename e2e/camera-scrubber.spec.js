const { test, expect } = require('@playwright/test');

// Keep mocked camera requests under page.route on subsequent visits.
test.use({ serviceWorkers: 'block' });

const recordingStart = new Date('2026-08-12T18:47:00.000Z');
const requestedTime = new Date(recordingStart.getTime() + 10_250);

function hlsBoundaryStub() {
  const fragments = Array.from({ length: 20 }, (_, index) => ({
    programDateTime: new Date(recordingStart.getTime() + index * 6_000).toISOString(),
    start: index * 6,
    duration: 6,
  }));

  return `
    class BrowserTestHls {
      static Events = {
        MANIFEST_PARSED: 'manifestParsed',
        LEVEL_LOADED: 'levelLoaded',
        ERROR: 'error'
      };
      static ErrorTypes = { NETWORK_ERROR: 'networkError' };
      static isSupported() { return true; }

      constructor() { this.handlers = {}; }
      loadSource(url) { this.url = url; }
      attachMedia(media) {
        this.media = media;
        let currentTime = 0;
        let paused = true;
        const range = {
          length: 1,
          start: () => 0,
          end: () => 120
        };
        Object.defineProperties(media, {
          currentTime: {
            configurable: true,
            get: () => currentTime,
            set: value => {
              currentTime = Number(value);
              media.dispatchEvent(new Event('timeupdate'));
            }
          },
          duration: { configurable: true, get: () => 120 },
          seekable: { configurable: true, get: () => range },
          buffered: { configurable: true, get: () => range },
          paused: { configurable: true, get: () => paused },
          ended: { configurable: true, get: () => false },
          readyState: { configurable: true, get: () => 4 }
        });
        media.play = () => {
          paused = false;
          media.dispatchEvent(new Event('play'));
          return Promise.resolve();
        };
        media.pause = () => {
          paused = true;
          media.dispatchEvent(new Event('pause'));
        };
      }
      on(event, handler) {
        this.handlers[event] = handler;
        if (event === BrowserTestHls.Events.MANIFEST_PARSED) {
          setTimeout(() => handler(event, {}), 0);
        }
        if (event === BrowserTestHls.Events.LEVEL_LOADED) {
          const fragments = ${JSON.stringify(fragments)};
          setTimeout(() => handler(event, { details: { fragments } }), 0);
        }
      }
      destroy() {}
    }
    window.Hls = BrowserTestHls;
  `;
}

test.beforeEach(async ({ page }) => {
  await page.route('**/hls.min.js', route => route.fulfill({
    contentType: 'application/javascript',
    body: hlsBoundaryStub(),
  }));

  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/timeline')) {
      return route.fulfill({ json: { segments: [], activity: [], events: [] } });
    }
    if (path.endsWith('/zones')) return route.fulfill({ json: { zones: [] } });
    if (path === '/api/cameras/test') {
      return route.fulfill({ json: { name: 'test', online: true, sleeping: false } });
    }
    return route.fulfill({ json: {} });
  });

  await page.route('**/partials/**', route => route.fulfill({
    contentType: 'text/html',
    body: '',
  }));
});

test('dragging recording progress seeks to the precise position', async ({ page }) => {
  await page.goto(`/camera?name=test&t=${encodeURIComponent(requestedTime.toISOString())}`);

  const scrubber = page.getByRole('slider', { name: 'Video position' });
  await expect(scrubber).toBeEnabled();
  await expect.poll(() => scrubber.inputValue()).toBe('10.25');

  const beforeLabel = await page.locator('#vc-time').textContent();
  const box = await scrubber.boundingBox();
  expect(box).not.toBeNull();
  expect(box.height).toBeGreaterThanOrEqual(44);

  const thumbWidth = 12;
  const usableWidth = box.width - thumbWidth;
  const startX = box.x + thumbWidth / 2 + (10.25 / 120) * usableWidth;
  const targetFraction = 0.4213;
  const targetValue = targetFraction * 120;
  const targetX = box.x + thumbWidth / 2 + targetFraction * usableWidth;
  const y = box.y + box.height / 2;

  await page.mouse.move(startX, y);
  await page.mouse.down();
  await page.mouse.move(targetX, y, { steps: 12 });
  await page.mouse.up();

  const result = await scrubber.evaluate(input => {
    const video = document.querySelector('#live-video');
    const label = document.querySelector('#vc-time').textContent;
    return {
      inputValue: Number(input.value),
      mediaTime: video.currentTime,
      label,
      ariaValue: input.getAttribute('aria-valuetext'),
      paused: video.paused,
    };
  });

  expect(Math.abs(result.inputValue - targetValue)).toBeLessThan(0.75);
  expect(Math.abs(result.mediaTime - targetValue)).toBeLessThan(0.75);
  expect(result.mediaTime).toBeCloseTo(result.inputValue, 1);
  expect(Math.abs(result.mediaTime % 6)).toBeGreaterThan(1);
  expect(result.label).not.toBe(beforeLabel);
  expect(result.ariaValue).toBe(`Recording at ${result.label}`);
  expect(result.paused).toBe(false);
});

test('returning to the same timeline position refreshes a replaced preview', async ({ page }) => {
  await page.route('**/api/cameras/test/timeline?*', route => route.fulfill({
    json: {
      segments: [{ start_time: '2026-08-10T00:00:00Z', end_time: '2026-08-15T00:00:00Z' }],
      activity: [], events: [],
    },
  }));
  let width = 320;
  await page.route('**/api/cameras/test/thumbnail?*', route => route.fulfill({
    headers: { 'Cache-Control': 'no-store' },
    contentType: 'image/svg+xml',
    body: `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="180"/>`,
  }));
  await page.goto(`/camera?name=test&t=${encodeURIComponent(requestedTime.toISOString())}`);
  const track = page.locator('#timeline-track');
  const preview = page.locator('.timeline-preview-img');
  await track.hover();
  await expect(preview).toBeVisible();
  await expect(preview).toHaveJSProperty('naturalWidth', 320);
  const timestamp = () => preview.evaluate(img => new URL(img.src).searchParams.get('t'));
  const first = await timestamp();

  await page.mouse.move(0, 0);
  await expect(preview).toBeHidden();
  width = 240;
  await track.hover();
  await expect(preview).toBeVisible();
  expect(await timestamp()).toBe(first);
  await expect(preview).toHaveJSProperty('naturalWidth', 240);
});

test('timeline previews stay inside the viewport and discard late images on leave', async ({ page }) => {
  await page.route('**/api/cameras/test/timeline?*', route => route.fulfill({
    json: { segments: [{ start_time: '2026-08-10T00:00:00Z', end_time: '2026-08-15T00:00:00Z' }], activity: [], events: [] },
  }));
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  let count = 0;
  await page.route('**/api/cameras/test/thumbnail?*', async route => {
    if (++count === 2) await gate;
    await route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"/>' });
  });
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString());
  const track = page.locator('#timeline-track');
  const preview = page.locator('.timeline-preview');
  await track.hover({ position: { x: 2, y: 8 } });
  await expect(preview).toBeVisible();
  expect((await preview.boundingBox()).x).toBeGreaterThanOrEqual(0);
  const pending = page.waitForRequest('**/api/cameras/test/thumbnail?*');
  await track.hover();
  await pending;
  await page.mouse.move(0, 0);
  const finished = page.waitForEvent('requestfinished', r => r.url().includes('/thumbnail?'));
  release();
  await finished;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await expect(preview).toBeHidden();
});

test('holding the timeline previews without seeking and a fast slide clears the previous frame', async ({ page }) => {
  await page.route('**/api/cameras/test/timeline?*', route => route.fulfill({
    json: { segments: [{ start_time: '2026-08-10T00:00:00Z', end_time: '2026-08-15T00:00:00Z' }], activity: [], events: [] },
  }));
  await page.route('**/api/cameras/test/thumbnail?*', route => route.fulfill({
    contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"/>',
  }));
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString());
  const track = page.locator('#timeline-track');
  await expect(page.locator('#vc-progress')).toHaveValue('10.25');
  await track.scrollIntoViewIfNeeded();
  await track.evaluate(el => {
    // Keep the slide inside the request throttle even on slow test machines.
    const now = Date.now();
    Date.now = () => now;
    // Synthetic touch pointers have no OS capture target.
    el.setPointerCapture = () => {};
    const rect = el.getBoundingClientRect();
    window.touchAt = (type, fraction) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'touch', pointerId: 7, clientX: rect.left + rect.width * fraction,
    }));
    window.touchAt('pointerdown', 0.3);
  });
  const preview = page.locator('.timeline-preview');
  await expect(preview).toBeVisible();
  const stamp = page.locator('.timeline-cursor-time');
  const before = await stamp.innerText();
  expect(await preview.evaluate(el => {
    window.touchAt('pointermove', 0.6);
    return el.offsetWidth;
  })).toBe(0);
  await expect(stamp).toBeInViewport();
  await expect(stamp).toHaveText(/^\d{2}:\d{2}:\d{2}$/);
  expect(await stamp.innerText()).not.toBe(before);
  await page.evaluate(() => window.touchAt('pointercancel', 0.6));
  await expect(preview).toBeHidden();
  await expect(page.locator('#vc-progress')).toHaveValue('10.25');
});

test('switching cameras during playback preserves the recording instant', async ({ page }) => {
  await page.route('**/api/cameras', route => route.fulfill({ json: { items: [
    { name: 'test', online: true }, { name: 'other', online: false },
  ] } }));
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString());
  await expect(page.locator('#vc-progress')).toHaveValue('10.25');
  await expect(page.locator('#camera-links a')).toHaveCount(1);
  await page.keyboard.press(']');
  await page.waitForURL(/name=other/);
  expect(new URL(page.url()).searchParams.get('t')).toBe(requestedTime.toISOString());
});

test('recording links start as soon as the camera resolves, with no timer gate', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-08-13T10:00:00Z') });
  await page.clock.pauseAt(new Date('2026-08-13T10:00:01Z'));
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString());
  await expect(page.locator('#playback-badge')).toBeVisible({ timeout: 2000 });
});

test('only the latest seek attaches when the camera player finishes loading', async ({ page }) => {
  const pending = Promise.withResolvers();
  let downloads = 0;
  await page.route('**/hls.min.js', route => {
    downloads++;
    pending.resolve(route);
  });
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString(), { waitUntil: 'domcontentloaded' });
  const route = await pending.promise;
  const latest = '2026-08-12T18:47:45.000Z';
  await page.evaluate(time => {
    window.lastSeek = window.startPlayback(new Date(time));
  }, latest);
  await route.fulfill({
    contentType: 'application/javascript',
    body: hlsBoundaryStub() + `
      window.attached = [];
      window.Hls.prototype.attachMedia = function() { window.attached.push(this.url); };
    `,
  });
  await page.evaluate(() => window.lastSeek);
  expect(downloads).toBe(1);
  expect(await page.evaluate(() => window.attached)).toEqual([
    '/api/cameras/test/playback.m3u8?start=' + encodeURIComponent(latest) + '&duration=3600',
  ]);
});

test('timeline prefetches one adjacent preview and consumes it on the next step', async ({ page }) => {
  await page.route('**/api/cameras/test/timeline?*', route => route.fulfill({
    json: { segments: [{ start_time: '2026-08-10T00:00:00Z', end_time: '2026-08-15T00:00:00Z' }], activity: [], events: [] },
  }));
  const requests = [];
  await page.route('**/api/cameras/test/thumbnail?*', route => {
    requests.push(new URL(route.request().url()).searchParams.get('t'));
    return route.fulfill({ contentType: 'image/svg+xml', headers: { 'Cache-Control': 'no-store' },
      body: `<svg xmlns="http://www.w3.org/2000/svg" width="${300 + requests.length}" height="180"/>` });
  });
  await page.goto('/camera?name=test&t=' + requestedTime.toISOString());
  const track = page.locator('#timeline-track');
  await track.scrollIntoViewIfNeeded();
  const preview = page.locator('.timeline-preview-img');
  const step = x => track.evaluate((el, x) => {
    const rect = el.getBoundingClientRect();
    el.dispatchEvent(new PointerEvent('pointermove', {
      pointerType: 'mouse', pointerId: 1, clientX: rect.left + rect.width / 2 + x,
    }));
  }, x);
  await step(0);
  await expect(preview).toHaveJSProperty('naturalWidth', 301);
  await step(2);
  await expect(preview).toHaveJSProperty('naturalWidth', 302);
  await expect.poll(() => requests.length, { timeout: 3000 }).toBe(3);
  const ahead = requests[2];
  expect(Date.parse(ahead)).toBeGreaterThan(Date.parse(requests[1]));
  await step(4);
  await expect(preview).toHaveJSProperty('naturalWidth', 303);
  expect(await preview.evaluate(img => new URL(img.src).searchParams.get('t'))).toBe(ahead);
  expect(requests.filter(t => t === ahead)).toHaveLength(1);

  // The timeline draws short gaps as a single block. A prediction must
  // still stop when the actual recording ends.
  const boundary = Date.parse(requests[1]);
  await page.route('**/api/cameras/test/timeline?*', route => route.fulfill({
    json: { segments: [
      { start_time: '2026-08-10T00:00:00Z', end_time: new Date(boundary + 1000).toISOString() },
      { start_time: new Date(boundary + 2500).toISOString(), end_time: '2026-08-15T00:00:00Z' },
    ], activity: [], events: [] },
  }));
  await page.reload();
  await track.scrollIntoViewIfNeeded();
  requests.length = 0;
  await step(0);
  await expect(preview).toHaveJSProperty('naturalWidth', 301);
  await step(2);
  await expect(preview).toHaveJSProperty('naturalWidth', 302);
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  expect(requests).toHaveLength(2);
});

test('the live playhead stays whole at both ends of the day', async ({ page }) => {
  const playhead = () => page.evaluate(() => {
    const track = document.getElementById('timeline-track');
    const line = document.getElementById('timeline-playhead');
    const edge = track.getBoundingClientRect();
    const { left, width, height } = line.getBoundingClientRect();
    const dot = parseFloat(getComputedStyle(line, '::before').width);
    const middle = left + width / 2 - edge.left;
    return {
      visible: height > 0,
      before: middle - dot / 2,
      after: edge.width - middle - dot / 2,
      share: (left - edge.left) / edge.width,
      hidden: track.scrollWidth - track.clientWidth,
    };
  });
  for (const time of ['00:00:05', '12:00:00', '23:59:30']) {
    await page.clock.setFixedTime(new Date(`2026-08-12T${time}`));
    await page.goto('/camera?name=test');
    await expect.poll(async () => (await playhead()).visible, { message: time }).toBe(true);
    // The page draws the live playhead on every frame once the camera is known.
    await expect(page.locator('#timeline-labels span').first()).toBeVisible();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const at = await playhead();
    expect(at.before, `${time}: room before the dot`).toBeGreaterThanOrEqual(-0.5);
    expect(at.after, `${time}: room after the dot`).toBeGreaterThanOrEqual(-0.5);
    expect(at.hidden, `${time}: content cut off`).toBeLessThanOrEqual(0);
    // A narrow track follows live with five minutes of three hours ahead.
    if (time === '12:00:00') {
      const wide = await page.evaluate(() => TimelineWindow.isWideTimeline(
        document.getElementById('timeline-track').offsetWidth, matchMedia('(pointer: fine)').matches));
      expect(at.share).toBeCloseTo(wide ? 0.5 : 1 - 300 / 10800, 2);
    }
  }
});
