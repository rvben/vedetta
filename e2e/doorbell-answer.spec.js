const { test, expect } = require('@playwright/test');
const { answerWebRTC } = require('./support/webrtc.cjs');

const offer = '**/api/cameras/front_door/webrtc/offer?quality=low';
const playlist = '**/api/cameras/front_door/live.m3u8?quality=low';

async function openDoorbell(page, video = true) {
  await page.clock.install();
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/talkback/capabilities')) return route.fulfill({ json: { supported: true, codec: 'PCMA' } });
    if (path.endsWith('/snapshot')) return route.fulfill({ status: 404 });
    return route.fulfill({ json: {} });
  });
  await answerWebRTC(page, offer, { audio: true, video });
  await page.route(playlist, () => {});
  await page.goto('/doorbell-answer.html?camera=front_door');
  await page.waitForFunction(() => window.startAudio !== undefined);
  await page.evaluate(() => window.startAudio());
  await expect.poll(() => page.evaluate(() => window.audioPackets())).toBeGreaterThan(20);
  return page.locator('#doorstep-video');
}

test('doorbell audio alone never unlocks the live controls', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Uses Web Audio in the sending peer');
  const video = await openDoorbell(page, false);
  await expect.poll(() => video.evaluate(v => v.currentTime)).toBeGreaterThan(0.25);
  expect(await video.evaluate(v => v.videoWidth)).toBe(0);
  await expect(page.locator('#doorstep-live-label')).toHaveText('CONNECTING', { timeout: 1000 });
  await expect(page.locator('#doorstep-talk')).toBeDisabled();
  await expect(page.locator('#doorstep-listen')).toBeDisabled();
  const fallback = page.waitForRequest(playlist, { timeout: 5000 });
  await page.clock.fastForward(9000);
  await fallback;
});

test('doorbell preserves a paused call and recovers when just the picture freezes', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Uses Chromium video counters and a Web Audio sender');
  const video = await openDoorbell(page);
  const label = page.locator('#doorstep-live-label');
  const frames = () => video.evaluate(v => v.getVideoPlaybackQuality().totalVideoFrames);
  await expect.poll(() => video.evaluate(v => v.srcObject?.getTracks().map(t => t.kind).sort())).toEqual(['audio', 'video']);
  await expect.poll(frames).toBeGreaterThan(5);
  await expect(label).toHaveText('LIVE');
  await expect(page.locator('#doorstep-talk')).toBeEnabled();
  for (let i = 0; i < 3; i++) {
    const before = await frames();
    await page.clock.fastForward(3500);
    await expect.poll(frames).toBeGreaterThan(before + 1);
  }
  await expect(label).toHaveText('LIVE');
  await video.evaluate(v => v.pause());
  await page.clock.fastForward(10000);
  await expect(label).toHaveText('LIVE');
  await video.evaluate(v => v.play());
  await page.evaluate(() => window.freezePicture());
  const packets = await page.evaluate(() => window.audioPackets());
  await expect.poll(() => page.evaluate(() => window.audioPackets())).toBeGreaterThan(packets + 20);
  const setHidden = hidden => page.evaluate(value => {
    Object.defineProperty(document, 'hidden', { value, configurable: true });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  await setHidden(true);
  await page.clock.fastForward(10000);
  await setHidden(false);
  await page.clock.fastForward(5000);
  await expect(label).toHaveText('LIVE');
  const fallback = page.waitForRequest(playlist, { timeout: 5000 });
  await page.clock.fastForward(4000);
  await fallback;
  await expect(label).toHaveText('RECONNECTING');
  await expect(page.locator('#doorstep-talk')).toBeDisabled();
  await expect(page.locator('#doorstep-listen')).toBeDisabled();
  // A cold playlist can take up to 16 seconds to become ready.
  await page.clock.fastForward(15000);
  await expect(label).toHaveText('RECONNECTING');
  await page.clock.fastForward(10000);
  await expect(label).toHaveText('SNAPSHOT');
  await expect(page.locator('#doorstep-error')).toBeVisible();
});

test('doorbell leaves a stalled offer and cancels recovery on End', async ({ page }) => {
  await page.clock.install();
  await page.route('**/api/**', route => route.fulfill({ json: {} }));
  await page.route(offer, () => {});
  await page.route(playlist, () => {});
  const requested = page.waitForRequest(offer);
  await page.goto('/doorbell-answer.html?camera=front_door');
  await requested;
  const fallback = page.waitForRequest(playlist, { timeout: 3000 });
  await page.clock.fastForward(16000);
  await fallback;
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await page.clock.fastForward(30000);
  await expect(page.locator('#doorstep-ended')).toBeVisible();
  await expect(page.locator('#doorstep-error')).toBeHidden();
  await expect(page.locator('#doorstep-video')).toHaveJSProperty('srcObject', null);
});

test('doorbell keeps playing muted when the browser blocks unmuting', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Uses Web Audio in the sending peer');
  await page.addInitScript(() => {
    const play = HTMLMediaElement.prototype.play;
    HTMLMediaElement.prototype.play = function() {
      if (this.muted) return play.call(this);
      this.pause();
      return Promise.reject(new DOMException('Gesture required', 'NotAllowedError'));
    };
  });
  const video = await openDoorbell(page);
  await expect(page.locator('#doorstep-listen-label')).toHaveText('Tap to hear');
  await expect(video).toHaveJSProperty('muted', true);
  await expect(video).toHaveJSProperty('paused', false);
});

for (const action of ['end', 'release']) {
  test('doorbell stops a microphone granted after ' + action, async ({ page, browserName }) => {
    test.skip(browserName !== 'chromium', 'Uses Web Audio in the sending peer');
    await page.addInitScript(() => {
      navigator.mediaDevices.getUserMedia = () => new Promise(resolve => {
        const mic = new AudioContext().createMediaStreamDestination().stream;
        window.grantMic = () => resolve(mic);
        window.micTrack = mic.getAudioTracks()[0];
      });
    });
    const video = await openDoorbell(page);
    let talkOffers = 0;
    await page.route('**/talkback/offer', () => { talkOffers++; });
    const talk = page.locator('#doorstep-talk');
    await expect(talk).toBeEnabled();
    await expect(video).toHaveJSProperty('muted', false);
    await talk.focus();
    await page.keyboard.down('Space');
    await page.waitForFunction(() => !!window.grantMic);
    await expect(video).toHaveJSProperty('muted', true);
    if (action === 'release') {
      await page.keyboard.up('Space');
      await expect(video).toHaveJSProperty('muted', false);
    } else {
      await page.getByRole('button', { name: 'End', exact: true }).click();
    }
    await page.evaluate(() => window.grantMic());
    await expect.poll(() => page.evaluate(() => window.micTrack.readyState)).toBe('ended');
    expect(talkOffers).toBe(0);
  });
}

test('doorbell playlist warmup and the first HLS picture share one deadline', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Exercises the bundled player with MediaSource');
  await page.clock.install();
  await page.addInitScript(() => {
    window.RTCPeerConnection = class { constructor() { throw new Error('No WebRTC'); } };
    const supports = HTMLMediaElement.prototype.canPlayType;
    HTMLMediaElement.prototype.canPlayType = function(type) {
      return type.includes('mpegurl') ? '' : supports.call(this, type);
    };
  });
  let manifest;
  await page.route('**/api/**', route => route.fulfill({ json: {} }));
  await page.route(playlist, route => { manifest = route; });
  await page.route('**/picture.ts', () => {});
  await page.goto('/doorbell-answer.html?camera=front_door');
  await expect.poll(() => !!manifest).toBe(true);
  await page.clock.fastForward(15000);
  const video = page.locator('#doorstep-video');
  await manifest.fulfill({
    contentType: 'application/vnd.apple.mpegurl',
    body: '#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\npicture.ts\n#EXT-X-ENDLIST\n',
  });
  await expect(video).toHaveJSProperty('paused', false);
  await expect(page.locator('#doorstep-live-label')).toHaveText('CONNECTING');
  await page.clock.fastForward(10000);
  await expect(page.locator('#doorstep-live-label')).toHaveText('SNAPSHOT', { timeout: 1000 });
});

test('denying microphone access restores doorbell listening', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'Uses Web Audio in the sending peer');
  await page.addInitScript(() => {
    HTMLVideoElement.prototype.requestVideoFrameCallback = undefined;
    navigator.mediaDevices.getUserMedia = () => Promise.reject(new DOMException('Denied', 'NotAllowedError'));
  });
  const video = await openDoorbell(page);
  const talk = page.locator('#doorstep-talk');
  await expect(talk).toBeEnabled();
  await expect(video).toHaveJSProperty('muted', false);
  await talk.press('Space');
  await expect(talk).toBeDisabled();
  await expect(page.locator('#doorstep-listen')).toHaveAttribute('aria-pressed', 'true');
  await expect(video).toHaveJSProperty('muted', false);
});

const savedAnswer = { event_id: 'ring-1', answered_by: 'operator', answered_at: '2026-06-10T12:00:00Z' };

async function openRing(page) {
  const request = Promise.withResolvers();
  await page.route('**/api/**', route => route.fulfill({ status: 404 }));
  await page.route('**/api/cameras/front_door/doorbell/ring-1/answer', route => request.resolve(route));
  await page.goto('/doorbell-answer.html?camera=front_door&event=ring-1');
  const answer = await request.promise;
  expect(answer.request().method()).toBe('POST');
  return answer;
}

test('ending while an answer is pending shows the eventual receipt without reopening the call', async ({ page }) => {
  const answer = await openRing(page);
  await page.getByRole('button', { name: 'End', exact: true }).click();
  const copy = page.locator('#doorstep-ended-copy');
  const receipt = page.locator('#ring-receipt');
  await expect(page.locator('#doorstep-ended')).toBeVisible();
  await expect(receipt).toBeHidden();
  await expect(copy).toContainText('Waiting for confirmation');
  const back = page.getByRole('link', { name: 'Back to cameras' });
  await back.focus();
  await answer.fulfill({ json: savedAnswer });
  await expect(copy).toContainText('marked answered');
  await expect(receipt).toHaveText('Front Door · Answered by operator');
  await expect(receipt.locator('img')).toHaveCount(0);
  await expect(back).toBeFocused();
  await expect(page.locator('#doorstep')).toHaveAttribute('data-state', 'ended');
  await expect(page.locator('#doorstep-video')).toHaveJSProperty('paused', true);
});

test('a rejected answer after End keeps the ring available for review', async ({ page }) => {
  const answer = await openRing(page);
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await answer.fulfill({ status: 404, json: { error: 'ring not found' } });
  await expect(page.locator('#doorstep-ended-copy')).toContainText('could not mark the ring answered');
  await expect(page.locator('#ring-receipt')).toBeHidden();
  await expect(page.getByRole('link', { name: 'Review doorbell activity' })).toHaveAttribute('href', '/doorbell.html');
});

test('a response for another ring cannot confirm this answer', async ({ page }) => {
  const answer = await openRing(page);
  await answer.fulfill({ json: { ...savedAnswer, event_id: 'ring-2' } });
  await expect(page.locator('#doorstep-answered-copy')).toHaveText('Answer unconfirmed');
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(page.locator('#doorstep-ended-copy')).toContainText('could not confirm');
  await expect(page.locator('#ring-receipt')).toBeHidden();
});

test('a manual view never sends an answer or shows a receipt', async ({ page }) => {
  const answers = [];
  await page.route('**/api/**', route => {
    if (route.request().url().endsWith('/answer')) answers.push(route.request().url());
    return route.fulfill({ status: 404 });
  });
  await page.goto('/doorbell-answer.html?camera=front_door');
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await expect(page.locator('#doorstep-ended-copy')).toContainText('No doorbell ring');
  await expect(page.locator('#ring-receipt')).toBeHidden();
  expect(answers).toEqual([]);
});

test('a slow ring can still confirm after the wait warning', async ({ page }) => {
  await page.clock.install();
  const answer = await openRing(page);
  await page.getByRole('button', { name: 'End', exact: true }).click();
  await page.clock.fastForward(16000);
  await expect(page.locator('#doorstep-ended-copy')).toContainText('could not confirm');
  await expect(page.locator('#ring-receipt')).toBeHidden();
  await answer.fulfill({ json: savedAnswer });
  await expect(page.locator('#ring-receipt')).toHaveText('Front Door · Answered by operator');
  await expect(page.locator('#doorstep-ended-copy')).toContainText('marked answered');
});
