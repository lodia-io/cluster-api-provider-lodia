---
paths:
  - "**/*.go"
---

# Comments in the code

- A comment says what nobody would guess from the code, at the line that it is about: an order that must hold, a race, a defect upstream, why not the obvious way ([Lodia's decision](https://github.com/lodia-io/lodia/blob/f556a8f8ef9af7ff8df160622ea73fc98162f9ae/docs/decisions/comments-say-what-code-cannot.md)).
- No comment on what the code, a name, a test, a message or a decision says already; an exported name needs none for its own sake.
- A test's name and messages say what it holds, so a comment there is for what surprises in how it is done.
- A sentence has at most 30 words and a comment at most 80, links and `@todo` not counted: `go test -count=1 ./test/docs` names each that is longer, in the files that git knows.
- A sentence stands on one line, and the links to its source stand under it, each on its own.
- A claim about Cluster API, Lodia or Kubernetes carries its source at a version, and goes with it.
- Before a comment goes, ask where its reason stands: some stand nowhere else.
- How things are now: no history, no measurements, no numbers of pull requests.
- The comments of `api/v1alpha1` are what `kubectl explain` prints: a field's starts with its name as YAML has it, and says the same as Lodia's where the field is Lodia's.
