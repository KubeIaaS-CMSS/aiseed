# Change-record gate

`make check-change-record` checks the committed feature-branch diff. Its trigger
list is `scripts/change-record-rules.txt`; tests are excluded. A contract change
requires an added or updated source document under `docs/`. Deleting a document
or changing only a translation under `docs-en/` does not satisfy it. Renames
check both paths.

A decision change requires an added or updated source ADR named
`docs/adr/NNNN-<slug>.md` in that same committed diff. Its YAML frontmatter must
contain explicit string fields describing the choice and rejected alternatives:

```yaml
---
decision: Keep direct node-to-node sync to avoid server relay bandwidth.
rejected: Relay all payloads through the server because it becomes a bottleneck.
---
```

The document body explains the context, consequences and verification. Empty,
non-string and placeholder fields (`TODO`, `TBD`, `N/A`, `待定`, for example),
identical decision/alternative text, and malformed YAML fail validation. Review
still checks whether these statements explain the actual change and why the
alternatives were rejected; syntax checks cannot prove that relationship.

An added or updated ADR only counts if its normalized `decision`/`rejected`
pair differs from every numbered ADR at the comparison base. Renaming or copying
a historical ADR cannot reuse its old decision, including when only prose or
whitespace changes. A renamed or copied record with a changed decision pair can
qualify. Unmodified historical ADRs, deleted ADRs, the ADR index, and translations
outside `docs/adr/` do not count.

Local preflight, GitHub pull requests and GitLab merge requests run the same
offline validation. Rules, changed paths and record contents are read from the
pinned committed head and comparison base. Uncommitted or staged files cannot
satisfy the record requirement or change the active trigger rules. There is no
private repository, companion MR, network request, token requirement or N/A flag.
The storage change and its enforcement tradeoffs are recorded in
[ADR 0104](../../docs/adr/0104-local-adr-decision-records.md).

GitHub pull requests compare against the merge base with
`origin/$GITHUB_BASE_REF`. GitLab merge requests require
`CI_MERGE_REQUEST_DIFF_BASE_SHA` and its comparison history. Both fail if their
base is missing or unavailable; Git checkouts must fetch the comparison history
(`fetch-depth: 0` on GitHub, `GIT_DEPTH: "0"` on GitLab). Local runs use
`CHANGE_RECORD_BASE` when supplied, otherwise a merge base with `wei/master` or
`origin/master`. Local checkouts without any comparison base retain the existing
explicit skip; merge-request checks never skip an unknown diff.

Default-branch, scheduled and release CI pipelines retain their existing skip:
the committed feature diff is enforced before merging. The CI graph checks
preserve the mandatory gate dependencies where configured. `make test` and
`make test-unit` wait for this check before starting expensive prerequisites,
including under `make -j`. Run `go test ./scripts/changerecord` for offline CLI
and record-validation regression tests.
