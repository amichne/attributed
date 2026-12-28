# Changelog

## [0.11.0](https://github.com/amichne/attributed/compare/v0.10.1...v0.11.0) (2026-12-28)


### Features

* delete the notes branch once its notes are on the notes ref ([#79](https://github.com/amichne/attributed/issues/79)) ([ab8d8b1](https://github.com/amichne/attributed/commit/ab8d8b182471b6cc8e67ed7ed02f249893e3ed18))


### Bug Fixes

* backfill a merged commit that also changes a binary file ([#76](https://github.com/amichne/attributed/issues/76)) ([b1b2062](https://github.com/amichne/attributed/commit/b1b2062a0870f562bbfed91a7b9609d6be3e2b71))
* keep attribution when a commit changes a submodule ([#78](https://github.com/amichne/attributed/issues/78)) ([8654d78](https://github.com/amichne/attributed/commit/8654d7837a3c9287ee0ce0e2d93a3b0bbb9e352d))

## [0.10.1](https://github.com/amichne/attributed/compare/v0.10.0...v0.10.1) (2026-12-24)


### Bug Fixes

* retry a refused notes push in the default mode too ([#73](https://github.com/amichne/attributed/issues/73)) ([14b7cf6](https://github.com/amichne/attributed/commit/14b7cf685df8b74591c792585e32c62b1a06a6bc))

## [0.10.0](https://github.com/amichne/attributed/compare/v0.9.2...v0.10.0) (2026-12-24)


### Features

* share notes through a branch when a remote refuses the notes ref ([#70](https://github.com/amichne/attributed/issues/70)) ([105cf64](https://github.com/amichne/attributed/commit/105cf64f37e95cee920b84f23a2c9d99928387da))

## [0.9.2](https://github.com/amichne/attributed/compare/v0.9.1...v0.9.2) (2026-12-23)


### Bug Fixes

* keep agent lines through commits, amends, and new branches ([#68](https://github.com/amichne/attributed/issues/68)) ([dae65ab](https://github.com/amichne/attributed/commit/dae65abb5494d41ab72d32878a9ee83af489125a))

## [0.9.1](https://github.com/amichne/attributed/compare/v0.9.0...v0.9.1) (2026-12-17)


### Bug Fixes

* avoid per-commit Git calls during amend and rebase ([#66](https://github.com/amichne/attributed/issues/66)) ([000194e](https://github.com/amichne/attributed/commit/000194e5d505b40f6a4551c25b2756d565780e98))

## [0.9.0](https://github.com/amichne/attributed/compare/v0.8.2...v0.9.0) (2026-12-11)


### Features

* browse recent commit attribution with an on-demand ledger ([#64](https://github.com/amichne/attributed/issues/64)) ([ca44f3d](https://github.com/amichne/attributed/commit/ca44f3d6d1825a5efe237663069432d08d0534bf))

## [0.8.2](https://github.com/amichne/attributed/compare/v0.8.1...v0.8.2) (2026-12-11)


### Bug Fixes

* find the repository from the folder the hook input names ([#62](https://github.com/amichne/attributed/issues/62)) ([ab7e52c](https://github.com/amichne/attributed/commit/ab7e52c256c1f372cceb93779e08e0cb99bbf307))

## [0.8.1](https://github.com/amichne/attributed/compare/v0.8.0...v0.8.1) (2026-12-09)


### Bug Fixes

* attribute writes from failed shell commands, MCP tools, and notebook edits ([#59](https://github.com/amichne/attributed/issues/59)) ([7d6d47b](https://github.com/amichne/attributed/commit/7d6d47ba41bf777cda2484134e0923e28a4ebf62))

## [0.8.0](https://github.com/amichne/attributed/compare/v0.7.0...v0.8.0) (2026-12-08)


### Features

* keep a ledger of every installed hook, with one view and one removal ([#57](https://github.com/amichne/attributed/issues/57)) ([2eefe96](https://github.com/amichne/attributed/commit/2eefe9643545870b4ed8c5bc86e595840531737d))

## [0.7.0](https://github.com/amichne/attributed/compare/v0.6.2...v0.7.0) (2026-12-08)


### ⚠ BREAKING CHANGES

* setup and install-hooks default to user scope with every agent and the Git hooks. The interactive selector and the --template flag are gone; --yes is accepted and does nothing.

### Features

* set up every agent for the user by default, without prompts ([#55](https://github.com/amichne/attributed/issues/55)) ([2712828](https://github.com/amichne/attributed/commit/27128286b800f1c0681bf00aba49564272d90c8e))


### Bug Fixes

* stop Git hooks from hanging on network prompts ([#54](https://github.com/amichne/attributed/issues/54)) ([7bf04a7](https://github.com/amichne/attributed/commit/7bf04a71d64889d86cd5fa4be6be74c052777d78))

## [0.6.2](https://github.com/amichne/attributed/compare/v0.6.1...v0.6.2) (2026-12-04)


### Bug Fixes

* record the model for Copilot and OpenCode edits ([#52](https://github.com/amichne/attributed/issues/52)) ([9cc76e5](https://github.com/amichne/attributed/commit/9cc76e553930769087258aa3b5e91c33d0d75b0b))

## [0.6.1](https://github.com/amichne/attributed/compare/v0.6.0...v0.6.1) (2026-12-03)


### Bug Fixes

* stop the post-pull backfill from downloading history ([#50](https://github.com/amichne/attributed/issues/50)) ([26a29e9](https://github.com/amichne/attributed/commit/26a29e9674c846d032b474d0cb807ac340306565))

## [0.6.0](https://github.com/amichne/attributed/compare/v0.5.0...v0.6.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* the amichne/attributed GitHub Action, the forge-merge command, and setup --workflow are removed. Delete .github/workflows/attribution.yml from repositories that used it; clones running v0.5.0 or later write those notes instead.

### Features

* drop the GitHub Action; GitHub merges need nothing on GitHub ([#47](https://github.com/amichne/attributed/issues/47)) ([2499dc0](https://github.com/amichne/attributed/commit/2499dc02649eb808376887fcd3f6cc4fd1d12dc5))

## [0.5.0](https://github.com/amichne/attributed/compare/v0.4.1...v0.5.0) (2026-12-01)


### Features

* follow renames in forge merge resolution and speed up note lookups ([#45](https://github.com/amichne/attributed/issues/45)) ([a8c528c](https://github.com/amichne/attributed/commit/a8c528c79d62d25ffb23cfaff61435863a109fea))
* reconstruct forge merges that main also changed ([#43](https://github.com/amichne/attributed/issues/43)) ([0aed728](https://github.com/amichne/attributed/commit/0aed72812a0201695f6419949dc305fddaeb5a31))
* resolve forge commits by note content without the Action ([#41](https://github.com/amichne/attributed/issues/41)) ([b80fcbb](https://github.com/amichne/attributed/commit/b80fcbb3060d69261010a3da4780da2f3c593e9e))
* write and push notes for forge commits from pull request notes ([#44](https://github.com/amichne/attributed/issues/44)) ([5951f0f](https://github.com/amichne/attributed/commit/5951f0fbc48e5f7eb6a0c1d76d42cb98b78804fb))

## [0.4.1](https://github.com/amichne/attributed/compare/v0.4.0...v0.4.1) (2026-11-30)


### Bug Fixes

* drop fetch warnings that have nothing to report ([#36](https://github.com/amichne/attributed/issues/36)) ([49e4d0d](https://github.com/amichne/attributed/commit/49e4d0dd643d4867902a577944cd1e0bb1d0e84a))

## [0.4.0](https://github.com/amichne/attributed/compare/v0.3.0...v0.4.0) (2026-11-30)


### Features

* fetch notes after a pull and offer the workflow in setup ([#34](https://github.com/amichne/attributed/issues/34)) ([f6c3348](https://github.com/amichne/attributed/commit/f6c3348dc08a31db926b895d7127e9fddd86d589))


### Bug Fixes

* keep attribution for lines the new base changed ([#32](https://github.com/amichne/attributed/issues/32)) ([55e17db](https://github.com/amichne/attributed/commit/55e17db3e4fd06eba7dc905d9a8ca3190138e22c))

## [0.3.0](https://github.com/amichne/attributed/compare/v0.2.0...v0.3.0) (2026-11-30)


### Features

* add a GitHub Action that writes notes for forge merges ([#29](https://github.com/amichne/attributed/issues/29)) ([9070e77](https://github.com/amichne/attributed/commit/9070e774733f02a9f2652a857af04a30548e5976))

## [0.2.0](https://github.com/amichne/attributed/compare/v0.1.0...v0.2.0) (2026-11-30)


### Features

* add an interactive setup command ([#23](https://github.com/amichne/attributed/issues/23)) ([45b3dec](https://github.com/amichne/attributed/commit/45b3dec83bec90a72949623b1e81c985f24fde3c))
* first-class Codex, Copilot, and Devin hooks ([#19](https://github.com/amichne/attributed/issues/19)) ([bc838b7](https://github.com/amichne/attributed/commit/bc838b7d4291d5cdebd9ede9bc2381419230f6c3))
* version agent plugins with each release and point setup at Homebrew ([#17](https://github.com/amichne/attributed/issues/17)) ([357298d](https://github.com/amichne/attributed/commit/357298d02e8461c0db1695b8c0a7df214b787718))


### Bug Fixes

* replace the legacy VS Code hook file with the Copilot hooks ([#21](https://github.com/amichne/attributed/issues/21)) ([fb50530](https://github.com/amichne/attributed/commit/fb5053038422283ce5182f73b43d87f829a9bede))

## 0.1.0 (2026-11-27)


### Features

* release with release-please, GoReleaser, and a Homebrew cask ([#12](https://github.com/amichne/attributed/issues/12)) ([7b4509f](https://github.com/amichne/attributed/commit/7b4509fc62afa5b1906af9b74dd5864a6606eb96))


### Bug Fixes

* publish releases through drafts and a tap deploy key ([#15](https://github.com/amichne/attributed/issues/15)) ([58cb699](https://github.com/amichne/attributed/commit/58cb69985a3414bc7ba7d9adb7f768b0441779c2))
