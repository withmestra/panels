# Contributing

Thanks for helping. The most useful thing you can add is a panel profile that has been tried on a real panel.

## Add a profile

A profile is a JSON file in [profile/builtin](profile/builtin). The format is in [SPEC.md](SPEC.md).

1. Start from the maker's published protocol document. Do not copy a profile from a product you do not have the right to copy. Put the document's name, version and date, and the pages you used, in the profile's `source` field (200 characters at most).
2. Write the profile. Only add a command the document describes exactly. If it does not say, leave the command out. A missing command is reported as not supported. A guessed one can do harm to someone's screen.
3. Add the id to `builtinFiles` in [profile/builtin.go](profile/builtin.go) and a comment there naming the document and anything you left out and why.
4. Add tests next to the other built-in tests (`builtin_*_test.go` in the repository root). Each command's frame should be checked byte for byte against an example in the document, and each reply template against a reply from the document or from a capture. Look at `builtin_lg_test.go` for the shape.
5. Run the tests:

   ```
   go test ./...
   ```

6. Run the profile against a real panel with `mestra-panels test --model <id> --serial <device>` (or `--host`), with `--power` if you can.

## Verified profiles

A profile has `"verified": false` until a person has run it against a real panel. To have a profile marked `"verified": true`, the pull request needs a hardware test result:

- the panel's brand and model, and its firmware version if you know it;
- how you connected (serial with a given cable and speed, or the network);
- the date;
- the full output of `mestra-panels test` (with `--json` if you can), showing each command and what the panel answered;
- anything the panel needed that is not obvious, for example a setting to change first.

Then end the profile's `source` with `Tested on <model> (<serial or network>), <YYYY-MM-DD>.` and set `verified` to `true`. Do not mark a profile verified from a document alone.

Without a test result, send the profile as `"verified": false`. It will be merged as unverified, and `mestra-panels list` shows it as not tested on a real panel.

## Changing code

- Every Go file starts with `// SPDX-License-Identifier: Apache-2.0`.
- Tests must not depend on the speed of the machine or the clock. Use counters and the injected `Sleeper`, not `time.Sleep`.
- Run `go vet ./...` and `go test ./...` before you send a change. They also run on macOS, Linux and Windows when you open a pull request.
- Sign off every commit (see above).
- Run `scripts/scrub.sh`. It fails if the repository mentions anything internal to the people who publish it.
- The format promise in SPEC.md matters: a schema 1 profile must keep loading in every later version. New things may be added. Nothing may be removed or changed in meaning.

## Sign off your commits

Every commit must be signed off under the [Developer Certificate of Origin](DCO) (DCO). The DCO is a short statement that you wrote the contribution, or otherwise have the right to submit it under the project's licence. Read it before your first contribution.

To sign off, add a `Signed-off-by` line to each commit message, using the name and email you commit as:

```
Signed-off-by: Alex Example <alex@example.com>
```

Git adds it for you with `-s`:

```sh
git commit -s -m "Add the Example X1 profile"
```

If you forgot, `git commit --amend -s` fixes the last commit, and `git rebase --signoff origin/main` fixes every commit on your branch. A check on each pull request (the `dco` job) fails until every commit carries a sign-off that matches its author.

There is no contributor licence agreement to sign. The sign-off is the whole agreement.

## Licence

By sending a change you agree that it is licensed under the Apache License 2.0, as the rest of the repository is.
