const {test, expect} = require('@playwright/test');

test.use({serviceWorkers:'block', timezoneId:'Europe/Amsterdam'});

test('coverage and health distinguish an interrupted recorder from an on-demand camera', async ({page}) => {
  const segments = [['11:01:00','11:04:00'], ['11:02:00','11:03:00'], ['11:04:12','11:05:00']].map(([a,b]) => ({
    start_time: '2026-11-24T' + a + 'Z', end_time: '2026-11-24T' + b + 'Z', size_bytes: 4096,
  }));
  const cameras = ['front_door','side_gate'].map(name => ({name, continuous:name==='front_door', segments, total_bytes:12288}));
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    const data = {
      '/api/recordings/calendar': {days:[24]},
      '/api/recordings/summary': {cameras, total_bytes:24576},
      '/api/health': {status:'degraded', checks:{recording_video:{
        front_door:{online:true,state:'stale',written_until:segments[0].end_time},
        porch:{online:false,state:'missing'},
      }}},
    };
    return route.fulfill({json:data[path] || {}});
  });
  await page.goto('/recordings?date=2026-11-24');
  const gaps=page.locator('.rec-gaps');
  await expect(gaps).toHaveCount(1, {timeout:3000});
  await gaps.locator('summary').focus();
  await page.keyboard.press('Enter');
  await expect(gaps).toContainText('12:04:00 to 12:04:12');
  await expect(gaps.getByRole('link')).toHaveAttribute('href',/name=front_door.*11%3A04%3A12/);
  const marker=page.locator('.rec-gap-mark');
  await expect(marker).toHaveCount(1);
  const bounds = await marker.evaluate(node => {
    const bar=node.parentElement.getBoundingClientRect(), mark=node.getBoundingClientRect();
    return {
      fraction:(mark.left-bar.left)/bar.width,
      layoutHeight:parseFloat(getComputedStyle(node.parentElement).height),
      height:bar.height,
      overflow:document.documentElement.scrollWidth-innerWidth,
    };
  });
  expect(bounds.fraction).toBeCloseTo(724/1440,2);
  const minHeight=page.viewportSize().width<=680 ? 44 : 20;
  expect(bounds.layoutHeight).toBeGreaterThanOrEqual(minHeight);
  // Fractional screen coordinates can make a 44px layout box measure 43.99997px.
  expect(bounds.height).toBeGreaterThanOrEqual(minHeight - 0.001);
  expect(bounds.overflow).toBe(0);
  await page.locator('.conn-status').first().click();
  const issues=page.locator('#health-detail-popover');
  await expect(issues).toContainText(/Front Door.*12:04:00/i);
  await expect(issues).toContainText(/Porch.*offline/i);
  await expect(issues).not.toContainText('1970');
});
