'use strict';
// Run: node --test internal/api/static/hlsrecovery.test.js
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { nextHlsErrorAction } = require('./hlsrecovery.js');

test('pre-start error within warmup budget keeps warming up', () => {
  assert.equal(
    nextHlsErrorAction({ started: false, warmupAttempts: 2, maxWarmupRetries: 15, restartsUsed: 0, maxRestarts: 1 }),
    'warmup-retry'
  );
});

test('pre-start error past warmup budget escalates', () => {
  assert.equal(
    nextHlsErrorAction({ started: false, warmupAttempts: 15, maxWarmupRetries: 15, restartsUsed: 0, maxRestarts: 1 }),
    'escalate'
  );
});

test('post-start error restarts live HLS once (the iOS resume fix)', () => {
  assert.equal(
    nextHlsErrorAction({ started: true, warmupAttempts: 0, maxWarmupRetries: 15, restartsUsed: 0, maxRestarts: 1 }),
    'restart'
  );
});

test('post-start error after the restart was already spent escalates', () => {
  assert.equal(
    nextHlsErrorAction({ started: true, warmupAttempts: 0, maxWarmupRetries: 15, restartsUsed: 1, maxRestarts: 1 }),
    'escalate'
  );
});

test('restart budget is a strict cap, not off-by-one', () => {
  assert.equal(
    nextHlsErrorAction({ started: true, warmupAttempts: 0, maxWarmupRetries: 15, restartsUsed: 2, maxRestarts: 1 }),
    'escalate'
  );
});
