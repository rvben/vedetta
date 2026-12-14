'use strict';
// A suspended iOS tab may request an evicted segment on resume. Give a
// previously playing stream one restart at the live edge. Before the
// first picture, errors consume the bounded playlist warmup budget.
function nextHlsErrorAction(state) {
  if (!state.started) {
    return state.warmupAttempts < state.maxWarmupRetries ? 'warmup-retry' : 'escalate';
  }
  return state.restartsUsed < state.maxRestarts ? 'restart' : 'escalate';
}

if (typeof module !== 'undefined' && module.exports) {
  module.exports = { nextHlsErrorAction };
}
