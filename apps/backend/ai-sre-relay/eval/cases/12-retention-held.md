## Root Cause: retention hold for an unknown chunk count (schedule ordering)

[…] The backup job created its archive and logged that there was no fresh chunk census, so the archive has no chunk count and retention holds […]

**CronJob schedules (the structural cause):** both run once a day. The census runs **after** the backup. So every night the backup creates its archive before that day's census exists, finds no fresh census, records no chunk count, and holds retention.

### Fix

Reorder the schedules so the census runs **before** the backup […]
