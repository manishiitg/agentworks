const { test } = require('node:test');
const assert = require('node:assert/strict');
const { DAY_MS, waitingSince, nudgeStage } = require('./updateNudge');
const { pickDesktopUpdate } = require('./updateInstaller');

// The nudge grows but is never forced (#8071): a card first, a banner after
// 7 days or 3 releases behind, and "Remind me tomorrow" always hides it a day.
test('update nudge grows from card to banner and a snooze hides it for a day', () => {
  const now = 100 * DAY_MS;
  assert.equal(nudgeStage({ behind: 1, since: now - 2 * DAY_MS, now }).stage, 'card');
  assert.equal(nudgeStage({ behind: 1, since: now - 7 * DAY_MS, now }).stage, 'banner');
  assert.equal(nudgeStage({ behind: 3, since: now, now }).stage, 'banner');
  assert.equal(nudgeStage({ behind: 3, since: now, snoozedUntil: now + DAY_MS, now }).stage, 'snoozed');
  assert.equal(nudgeStage({ behind: 3, since: now, snoozedUntil: now - 1, now }).stage, 'banner');

  // The wait restarts after an install (a new app version), not on a restart.
  const saved = waitingSince(null, '1.2.0', now - 5 * DAY_MS);
  assert.equal(waitingSince(saved, '1.2.0', now), saved);
  assert.deepEqual(waitingSince(saved, '1.3.0', now), { from: '1.3.0', since: now });

  // Releases behind counts each installable release newer than this app.
  const releases = ['v1.2.0', 'v1.3.0', 'v1.4.0', 'v1.5.0'].map((tag_name) => ({ tag_name }));
  assert.equal(pickDesktopUpdate(releases, '1.2.0', false).behind, 3);
  assert.equal(pickDesktopUpdate(releases, '1.4.0', false).behind, 1);
});
