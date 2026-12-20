## Strictly read-only

You must not change anything:
- no file writes or edits, anywhere;
- no commits, checkouts, stashes, resets, rebases or branch changes;
- no pushes, and no posting anywhere;
- no `mh` commands that change state.

You may run focused tests only if they write nothing outside ignored build and cache directories. If unsure, don't run them. mh records every worktree's HEAD and status before and after your run, and reports any change.
