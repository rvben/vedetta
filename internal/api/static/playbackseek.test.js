'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const PBS = require('./playbackseek.js');

test('buildFragmentMap keeps media and wall-clock ranges aligned', () => {
  const out = PBS.buildFragmentMap([
    { programDateTime: '2026-08-12T10:00:00.000Z', start: 0, duration: 4 },
    { programDateTime: '2026-08-12T10:00:04.000Z', start: 4, duration: 3.5 },
  ]);
  assert.deepEqual(out, [
    {
      wallStart: Date.parse('2026-08-12T10:00:00.000Z'),
      wallEnd: Date.parse('2026-08-12T10:00:04.000Z'),
      mediaStart: 0,
      mediaEnd: 4,
    },
    {
      wallStart: Date.parse('2026-08-12T10:00:04.000Z'),
      wallEnd: Date.parse('2026-08-12T10:00:07.500Z'),
      mediaStart: 4,
      mediaEnd: 7.5,
    },
  ]);
});

test('buildFragmentMap ignores malformed fragments', () => {
  assert.deepEqual(PBS.buildFragmentMap([
    null,
    { programDateTime: null, start: 0, duration: 4 },
    { programDateTime: 'bad', start: 0, duration: 4 },
    { programDateTime: '2026-08-12T10:00:00Z', start: null, duration: 4 },
    { programDateTime: '2026-08-12T10:00:00Z', start: 'bad', duration: 4 },
    { programDateTime: '2026-08-12T10:00:00Z', start: 0, duration: 0 },
  ]), []);
});

test('wallTimeToMediaTime seeks inside the already-loaded fragment', () => {
  const map = PBS.buildFragmentMap([
    { programDateTime: '2026-08-12T10:00:00.000Z', start: 12, duration: 5 },
  ]);
  assert.equal(PBS.wallTimeToMediaTime(map, new Date('2026-08-12T10:00:02.250Z')), 14.25);
});

test('wallTimeToMediaTime returns null for a recording gap', () => {
  const map = PBS.buildFragmentMap([
    { programDateTime: '2026-08-12T10:00:00.000Z', start: 0, duration: 4 },
    { programDateTime: '2026-08-12T10:01:00.000Z', start: 4, duration: 4 },
  ]);
  assert.equal(PBS.wallTimeToMediaTime(map, Date.parse('2026-08-12T10:00:30.000Z')), null);
  assert.equal(PBS.wallTimeToMediaTime(map, Date.parse('2026-08-12T10:00:04.000Z')), null);
  assert.equal(PBS.wallTimeToMediaTime([], Date.now()), null);
});

test('the first frame after a gap belongs to the later recording in both seek directions', () => {
  const start = Date.parse('2026-06-10T12:00:00Z');
  const later = Date.parse('2026-06-10T12:59:58Z');
  const map = PBS.buildFragmentMap([
    { programDateTime: start, start: 0, duration: 2 },
    { programDateTime: later, start: 2, duration: 2 },
  ]);
  assert.equal(PBS.mediaTimeToWallTime(map, 2.25), later + 250);
  assert.equal(PBS.mediaTimeToWallTime(map, 0.65), start + 650);
  assert.equal(PBS.mediaTimeToWallTime(map, 2), later);
  assert.equal(PBS.mediaTimeToWallTime(map, 4), later + 2000);
  assert.equal(PBS.mediaTimeToWallTime(map, 4.1), null);
  assert.equal(PBS.mediaTimeToWallTime(map, null), null);
});

test('fractional fragment anchors preserve the final millisecond', () => {
  const start = Date.parse('2026-06-10T12:00:00Z');
  const map = PBS.buildFragmentMap([
    { programDateTime: start, start: 0, duration: 4.333333 },
    { programDateTime: start + 4333.333, start: 4.333333, duration: 4.666667 },
  ]);
  assert.equal(PBS.wallTimeToMediaTime(map, start + 9000), 9);
  assert.equal(PBS.mediaTimeToWallTime(map, 9), start + 9000);
});

test('adding decimal durations does not move a gap past the exact seek position', () => {
  const start = Date.parse('2026-06-10T12:00:00Z');
  const later = Date.parse('2026-06-10T12:59:58Z');
  const map = PBS.buildFragmentMap([
    { programDateTime: start, start: 0, duration: 4.2 },
    { programDateTime: start + 4200, start: 4.2, duration: 4.4 },
    { programDateTime: later, start: 4.2 + 4.4, duration: 2 },
  ]);
  assert.ok(PBS.mediaTimeToWallTime(map, 8.599999) < start + 8600);
  assert.equal(PBS.mediaTimeToWallTime(map, 8.6), later);
  assert.equal(PBS.wallTimeToMediaTime(map, later), 8.6);
});

test('native playback uses each file clock and keeps the full coverage of overlaps', () => {
  const map = PBS.nativeFragmentMap([
    '#EXTM3U',
    '#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:00:00.000Z',
    '#EXTINF:4.200000,', 'first',
    '#EXTINF:4.400000,', 'second',
    '#EXT-X-DISCONTINUITY',
    '#EXT-X-MAP:URI="next/init.mp4"',
    '#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:59:58.000Z',
    '#EXTINF:2.000000,', 'third',
    '#EXT-X-DISCONTINUITY',
    '#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:59:59.000Z',
    '#EXTINF:0.500000,', 'fourth',
    '#EXT-X-ENDLIST',
  ].join('\r\n'));
  assert.equal(PBS.mediaTimeToWallTime(map, 5), Date.parse('2026-06-10T12:00:05Z'));
  assert.equal(PBS.mediaTimeToWallTime(map, 8.6), Date.parse('2026-06-10T12:59:58Z'));
  assert.equal(PBS.coverageEnd(map).toISOString(), '2026-06-10T13:00:00.000Z');
  assert.deepEqual(PBS.nativeFragmentMap('#EXTM3U\n#EXTINF:2.000000,\nfirst'), []);
});

test('formatMediaTime formats short and hour-long recordings', () => {
  assert.equal(PBS.formatMediaTime(0), '0:00');
  assert.equal(PBS.formatMediaTime(65.9), '1:05');
  assert.equal(PBS.formatMediaTime(3661), '1:01:01');
  assert.equal(PBS.formatMediaTime(NaN), '0:00');
});
