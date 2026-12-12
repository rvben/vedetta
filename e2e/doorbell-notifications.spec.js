const { test, expect } = require('@playwright/test');
const { mockApplication } = require('./support/application-fixtures.cjs');

test.use({ serviceWorkers: 'block' });
test.beforeEach(async ({ page }) => {
  await mockApplication(page);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super();
        if (url === '/api/events/stream') window.rings = this;
      }
      close() {}
    };
  });
  await page.goto('/doorbell.html');
});

async function send(page, type, data) {
  await page.evaluate(([type, data]) => {
    window.rings.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
  }, [type, data]);
}

test('simultaneous rings stay separate and update only their own controls', async ({ page }) => {
  const first = { camera: 'front_door', event_id: 'ring-1' };
  const second = { camera: 'side_gate', event_id: 'ring-2' };
  await send(page, 'doorbell', first);
  await send(page, 'doorbell', second);
  await send(page, 'doorbell', first);
  const rings = page.locator('.doorbell-notification');
  await expect(rings).toHaveCount(2);
  const [upper, lower] = await rings.evaluateAll(nodes => nodes.map(n => n.getBoundingClientRect().toJSON()).sort((a, b) => a.top - b.top));
  expect(upper.bottom).toBeLessThanOrEqual(lower.top);
  await send(page, 'doorbell_person', { ...first, person: 'Visitor' });
  const front = page.locator('[data-ring="ring-1"]');
  const side = page.locator('[data-ring="ring-2"]');
  await expect(front).toContainText('Visitor at the door');
  await expect(side).toContainText('Someone at the door');
  await send(page, 'doorbell_answered', first);
  await expect(front).toHaveCount(0);
  await side.getByRole('button', { name: 'Answer', exact: true }).click();
  await expect(page).toHaveURL(/doorbell-answer\.html\?camera=side_gate&event=ring-2$/);
});

test('a narrow screen with double-size text keeps the visitor name readable', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 560 });
  await page.addStyleTag({ content: 'html { font-size: 32px }' });
  await send(page, 'doorbell', { camera: 'front_door', event_id: 'ring-1', person: 'Visitor' });
  const title = page.locator('.doorbell-title');
  await expect(title).toHaveText('Visitor at the door');
  const lines = await title.evaluate(node => node.offsetHeight / parseFloat(getComputedStyle(node).lineHeight));
  expect(Math.round(lines)).toBeLessThanOrEqual(3);
  expect(await page.locator('.doorbell-rings').evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

test('a failed acknowledgement keeps the ring available for retry', async ({ page }) => {
  const ring = { camera: 'front_door', event_id: 'ring-1' };
  let attempts = 0;
  await page.route('**/api/cameras/front_door/doorbell/ring-1/answer', route => {
    expect(route.request().method()).toBe('POST');
    attempts++;
    return route.fulfill(attempts === 1 ? { status: 503 } : { json: { event_id: ring.event_id, answered_at: '2026-01-01T10:00:00Z' } });
  });
  await send(page, 'doorbell', ring);
  const banner = page.locator('[data-ring="ring-1"]');
  const acknowledge = banner.getByRole('button', { name: 'Acknowledge' });
  await acknowledge.click();
  await expect(banner.getByRole('alert')).toContainText('Try again');
  await acknowledge.click();
  await expect(banner).toHaveCount(0);
  expect(attempts).toBe(2);
});

test('a burst reveals the newest ring without scrolling away from a focused action', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 560 });
  const search = page.getByLabel('Search doorbell rings');
  await search.focus();
  for (let i = 0; i < 6; i++) {
    await send(page, 'doorbell', {
      camera: 'side_gate', event_id: 'ring-' + i,
      person: i === 2 ? 'VisitorWithAnExtremelyLongUnbrokenNameAtTheDoorbell' : '',
    });
  }
  await expect(search).toBeFocused();
  const list = page.locator('.doorbell-rings');
  expect(await list.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  const newest = page.locator('[data-ring="ring-5"]').getByRole('button', { name: 'Answer', exact: true });
  await expect(newest).toBeInViewport({ ratio: 0.99 });
  const oldest = page.locator('[data-ring="ring-0"]').getByRole('button', { name: 'Dismiss notification' });
  await oldest.focus();
  await send(page, 'doorbell', { camera: 'front_door', event_id: 'latest' });
  await expect(oldest).toBeFocused();
  await expect(oldest).toBeInViewport({ ratio: 0.99 });
  await oldest.press('Enter');
  const summary = page.locator('.doorbell-notifications summary');
  await expect(summary).toBeFocused();
  await expect(summary).toHaveText('6 doorbell rings');
  await summary.press('Enter');
  await expect(list).toBeHidden();
  await summary.press('Enter');
  await expect(list).toBeVisible();
});
