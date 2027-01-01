## Wait for the author

The author has the next move. Make sure that `progress.md` says which commit this round was about, remove `waiting`, and put into `next` what to look at first when they answer. Then tell the user that there's nothing to do here for now, and end your turn. Don't poll.

If the user comes back to it, run `mh review refresh`. New commits or answers since this round begin a new round: go back to the `summary` phase. If the PR was merged or closed, or the user has had enough of it, go on to `done`.
