// Runs in an authenticated, disposable Playwright page on the camera wall.
// No screenshots, video, camera URLs or credentials are logged.
const assert = require('node:assert/strict');

module.exports = async function checkLive(page, budget = 1000) {
  assert.ok(Number.isFinite(budget) && budget > 0);
  const links = await page.locator('.cam-card[data-state=live] .cam-link').evaluateAll(nodes => nodes.map(n => n.href));
  assert.ok(links.length >= 2, 'Need two live cameras for a switch measurement');
  const origin = new URL(page.url()).origin;
  assert.ok(links.every(link => new URL(link).origin === origin));
  await page.addInitScript(() => {
    document.addEventListener('DOMContentLoaded', () => {
      const video = document.querySelector('#live-video');
      if (!video) return;
      video.requestVideoFrameCallback((time, first) => {
        window.firstFrame = Math.round(time);
        video.requestVideoFrameCallback(function next(_, frame) {
          if (frame.mediaTime > first.mediaTime + .12) window.videoAdvanced = true;
          else video.requestVideoFrameCallback(next);
        });
      });
    });
  });
  const samples = {open:[],switch:[]};
  for (let i=0; i<links.length; i++) {
    await page.goto(links[i], {waitUntil:'domcontentloaded'});
    for (const action of ['open','switch']) {
      if (action === 'switch') {
        const target = links[(i+1)%links.length];
        await page.waitForSelector('#camera-links a', {state:'attached'});
        await Promise.all([
          page.waitForURL(target, {waitUntil:'domcontentloaded'}),
          page.evaluate(url => Array.from(document.querySelectorAll('#camera-links a')).find(n=>n.href===url).click(),target),
        ]);
      }
      await page.waitForFunction(()=>window.videoAdvanced, null, {timeout:8000});
      samples[action].push(await page.evaluate(()=>window.firstFrame));
    }
  }
  console.log('First displayed frame in ms', samples);
  for(const [action,values] of Object.entries(samples)) {
    const ordered = values.toSorted((a,b)=>a-b);
    const median = (ordered[Math.floor((values.length-1)/2)]+ordered[Math.floor(values.length/2)])/2;
    assert.ok(median <= budget, action+' median exceeds '+budget+' ms');
  }
};
