'use strict';
// The fragment map connects a recording's wall clock to the continuous
// media timeline shared by native HLS and hls.js.

var PlaybackSeek = {};

// EXTINF durations have six decimal places. Adding them in hls.js can
// otherwise put the next file a fraction of a microsecond past a seek.
function playlistSeconds(seconds) {
  return Math.round(seconds * 1e6) / 1e6;
}

PlaybackSeek.buildFragmentMap = function(fragments) {
  if (!Array.isArray(fragments)) return [];
  return fragments.map(function(frag) {
    if (!frag || frag.programDateTime == null) return null;
    // hls.js derives intermediate anchors with fractional milliseconds.
    // Passing them through Date would truncate every such anchor.
    var wallStart = typeof frag.programDateTime === 'number'
      ? frag.programDateTime : new Date(frag.programDateTime).getTime();
    var mediaStart = frag.start;
    var duration = frag.duration;
    if (!Number.isFinite(wallStart) || !Number.isFinite(mediaStart) || !Number.isFinite(duration) || duration <= 0) return null;
    return {
      wallStart: wallStart,
      wallEnd: wallStart + duration * 1000,
      mediaStart: playlistSeconds(mediaStart),
      mediaEnd: playlistSeconds(mediaStart + duration),
    };
  }).filter(function(entry) { return entry !== null; });
};

// Native HLS hides the fragment list. Vedetta's VOD playlist anchors each
// file with a date and supplies each chunk's length in seconds.
PlaybackSeek.nativeFragmentMap = function(playlist) {
  var fragments = [];
  var wall = null;
  var start = 0;
  for (var line of playlist.split(/\r?\n/)) {
    if (line === '#EXT-X-DISCONTINUITY') {
      wall = null;
    } else if (line.startsWith('#EXT-X-PROGRAM-DATE-TIME:')) {
      wall = Date.parse(line.slice(line.indexOf(':') + 1));
    } else if (line.startsWith('#EXTINF:')) {
      var duration = Number(line.slice('#EXTINF:'.length).split(',')[0]);
      if (!Number.isFinite(wall) || !Number.isFinite(duration) || duration <= 0) return [];
      fragments.push({ programDateTime: wall, start: start, duration: duration });
      start += duration;
      wall += duration * 1000;
    }
  }
  return PlaybackSeek.buildFragmentMap(fragments);
};

// A shorter overlapping recording can end before an earlier file. The
// next request starts after all the video already covered by this playlist.
PlaybackSeek.coverageEnd = function(map) {
  if (!map.length) return null;
  var end = map[0].wallEnd;
  for (var i = 1; i < map.length; i++) end = Math.max(end, map[i].wallEnd);
  return new Date(Math.round(end));
};

// Return the exact media time corresponding to target (Date or epoch ms), or
// null when that wall-clock instant is not represented by this playlist.
PlaybackSeek.wallTimeToMediaTime = function(map, target) {
  var targetMs = target instanceof Date ? target.getTime() : Number(target);
  if (!Array.isArray(map) || !isFinite(targetMs)) return null;
  for (var i = 0; i < map.length; i++) {
    var entry = map[i];
    if (i === map.length - 1 && targetMs === entry.wallEnd) return entry.mediaEnd;
    if (targetMs >= entry.wallStart && targetMs < entry.wallEnd) {
      return entry.mediaStart + (targetMs - entry.wallStart) / 1000;
    }
  }
  return null;
};

// At a shared media boundary the new picture belongs to the later file,
// which may start minutes after the preceding one ended.
PlaybackSeek.mediaTimeToWallTime = function(map, seconds) {
  if (!Array.isArray(map) || !Number.isFinite(seconds)) return null;
  for (var i = 0; i < map.length; i++) {
    var entry = map[i];
    if (i === map.length - 1 && seconds === entry.mediaEnd) return entry.wallEnd;
    if (seconds >= entry.mediaStart && seconds < entry.mediaEnd) {
      return entry.wallStart + (seconds - entry.mediaStart) * 1000;
    }
  }
  return null;
};

PlaybackSeek.formatMediaTime = function(seconds) {
  if (!isFinite(seconds) || seconds < 0) return '0:00';
  seconds = Math.floor(seconds);
  var h = Math.floor(seconds / 3600);
  var m = Math.floor((seconds % 3600) / 60);
  var s = String(seconds % 60).padStart(2, '0');
  return h > 0
    ? h + ':' + String(m).padStart(2, '0') + ':' + s
    : m + ':' + s;
};

if (typeof module !== 'undefined' && module.exports) {
  module.exports = PlaybackSeek;
}
