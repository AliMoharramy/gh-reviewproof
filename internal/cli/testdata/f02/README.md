# F02 synthetic JSON reports

These reports are emitted by `TestF02SyntheticJSONReports` through the synthetic CLI runtime. The test exercises the real Inspector, ConsistencyCoordinator, report builder, and JSON output path without network access or credentials. All repository, pull request, comment, thread, author, and file identifiers are invented.

Regenerate the fixtures from the repository root with:

```bash
UPDATE_F02_REPORTS=1 go test ./internal/cli -run '^TestF02SyntheticJSONReports$' -count=1
```

Review the fixture diff after regeneration. Run the same command without `UPDATE_F02_REPORTS=1` to verify deterministic output and strict report decoding.
