# Labelled incidents

Each entry in `incidents.yaml` is a small app from `apps/`, one production signal on one of its
handlers, and the cause a person marked as right: the rule (in the function named) that should
take the signal, or `none` when nothing in the code explains it and only Tomosu Agent can find
the cause. `reject` lists plausible but wrong rules that must not take it.

`engine/book/incidents_test.go` (part of `make ci`) runs every incident through the real rules,
the code index and the runtime investigation, and fails when fewer than 80% are right in any
family. To add one: write the app, add the entry, run
`go test ./book/ -run TestLabelledIncidents -v` from `engine/`.
