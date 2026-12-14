'use strict';

// The growing update nudge (#8071): a downloaded update first shows as a card,
// which comes back once a day after it is closed; after 7 days, or 3 releases
// behind, it becomes a banner. "Remind me tomorrow" hides either for a day.
// Nothing is ever installed without the person's click.

const DAY_MS = 24 * 60 * 60 * 1000;
const BANNER_AFTER_DAYS = 7;
const BANNER_AFTER_BEHIND = 3;

// waitingSince keeps when this app version first had an update waiting, so the
// days count across restarts and start again after an install.
function waitingSince(saved, currentVersion, now) {
  if (saved && saved.from === currentVersion && Number.isFinite(saved.since) && saved.since <= now) return saved;
  return { from: currentVersion, since: now };
}

// nudgeStage is what a ready update shows: 'card', 'banner', or 'snoozed'.
function nudgeStage({ behind = 0, since, snoozedUntil = 0, now }) {
  const waitingDays = Number.isFinite(since) ? Math.max(0, Math.floor((now - since) / DAY_MS)) : 0;
  let stage = waitingDays >= BANNER_AFTER_DAYS || behind >= BANNER_AFTER_BEHIND ? 'banner' : 'card';
  if (Number.isFinite(snoozedUntil) && snoozedUntil > now) stage = 'snoozed';
  return { stage, waitingDays };
}

module.exports = { DAY_MS, waitingSince, nudgeStage };
