# Low-level designs

One file per Go package, written when the package is built (see [DESIGN.md](../DESIGN.md)). Each one covers:

1. **Purpose:** one sentence.
2. **Public API:** exported types and functions; this is what other packages may use.
3. **Files:** what lives where inside the package.
4. **Internal flow:** what calls what.
5. **Rules and defaults:** the behaviour the tests pin down.
6. **Errors:** what can fail and how callers tell the cases apart.
7. **Tests:** which test covers which rule.
8. **Extending it:** where a future change goes.

| Package | Status |
|---|---|
| [appconfig](appconfig.md) | ✅ built |
