## Root cause

**Deliberate scheduled restart — not a crash. No action needed.**

The alert fired because the game server container restarted once in the last hour. The restart lines up exactly with a scheduled maintenance job: […] the daily scheduled-restart CronJob's job was created just before and completed successfully just after — it ran exactly across the restart. […] Container Running/Ready, players connected; no `OOMKilled`, crash dump, or fatal errors in current logs.
