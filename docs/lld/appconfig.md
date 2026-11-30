# LLD — `internal/appconfig`

## 1. Purpose
Turn an app's `skiff.yaml` into a typed `Config` that the rest of Skiff can trust without re-checking.

## 2. Public API

```go
func Load(path string) (Config, error)   // read the file, then Parse
func Parse(data []byte) (Config, error)  // pure: bytes in, Config or error out

type Config struct {
    Name      string
    Port      int
    Instances int
    Health    Health            // Path, Interval, Timeout, HealthyAfter
    Resources Resources         // NanoCPUs, MemoryBytes (Docker API units)
    Env       map[string]string // nil when the file has no env block
}

type FieldError struct{ Field, Problem string } // one invalid field
```

Guarantee: if the error is `nil`, every field in `Config` is valid and every default is applied.

## 3. Files

| File | Contents |
|---|---|
| `appconfig.go` | Public types, `Parse`, `Load`, `FieldError` |
| `raw.go` | `rawConfig` (the file as written), the defaults, `toConfig` (validation), the `valueOr` helper |
| `units.go` | `parseCPU`, `parseMemory`, Docker's memory minimum |
| `appconfig_test.go` | Black-box tests (`package appconfig_test`) |

## 4. Internal flow

```
Load(path)
  └─ os.ReadFile ──(error)──> wrap "read app config: %w"   (keeps fs.ErrNotExist)
  └─ Parse(data)
       └─ yaml.Decoder with KnownFields(true) → rawConfig
            empty input → io.EOF → treated as an empty document
            unknown key / bad YAML → "decode skiff.yaml: %w"
       └─ rawConfig.toConfig()
            for each field: valueOr(raw, default) → convert → check → fail(field, msg)
            ├─ parsePositiveDuration   (health.interval, health.timeout)
            ├─ parseCPU                (resources.cpu)
            └─ parseMemory             (resources.memory)
            errors collected → errors.Join(...) | Config
  └─ Parse error ──> wrap "<path>: %w"
```

**Why two structs.** `rawConfig` uses pointers (`*int`, `*string`) so "not written" (`nil` → default) is different from "written as 0" (→ validation error). `Config` uses plain types because, by the time it exists, every value is known and valid.

## 5. Rules and defaults

| Field | Default | Rule |
|---|---|---|
| `name` | — (required) | DNS label: `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` |
| `port` | — (required) | 1–65535 |
| `instances` | 1 | ≥ 1 |
| `health.path` | `/health` | starts with `/` |
| `health.interval` | 2s | Go duration, > 0 |
| `health.timeout` | 1s | Go duration, > 0, ≤ `health.interval` (compared only when both are valid) |
| `health.healthy_after` | 3 | ≥ 1 |
| `resources.cpu` | 0.5 | number > 0 (quoted or bare); stored ×1e9 as NanoCPUs |
| `resources.memory` | 256m | integer + optional `b`/`k`/`m`/`g` (binary, case-insensitive); ≥ 6 MiB; overflow rejected |
| `env.<KEY>` | none | key matches `^[A-Za-z_][A-Za-z0-9_]*$`; checked in sorted order |
| any other key | — | rejected at decode time |

## 6. Errors

| Situation | What the caller gets | How to detect it |
|---|---|---|
| File missing | wrapped `fs.ErrNotExist` | `errors.Is(err, fs.ErrNotExist)` |
| Malformed YAML or unknown key | wrapped YAML error | non-nil error that isn't a `FieldError` |
| One or more invalid fields | `errors.Join` of `*FieldError` | walk the tree with `errors.As` (see `fieldsOf` in the tests) |

Message format: `<path>: <field>: <problem>`, with one line per field.

## 7. Tests

| Test | Covers |
|---|---|
| `TestParse_ValidFile` | every field mapped and converted (F-001 test 1) |
| `TestParse_AppliesDefaults` | all defaults (F-001 test 3) |
| `TestParse_ValidationErrors` | 20 invalid cases, incl. several errors at once and empty file (F-001 test 2) |
| `TestParse_MemoryUnits`, `TestParse_CPUQuotedOrBare` | unit parsing |
| `TestParse_RejectsUnknownKeys`, `TestParse_RejectsMalformedYAML` | strict decoding |
| `TestParse_RejectsOverflowingMemory` | overflow guard |
| `TestLoad_ReadsFile`, `TestLoad_MissingFileIsNotExist`, `TestLoad_InvalidFileErrorNamesPathAndField` | file handling and error wrapping |

Coverage: 98.9%.

## 8. Extending it

To add a field:
1. Add it to `rawConfig` as a pointer, with a yaml tag.
2. Add it to `Config` as a plain type.
3. Add a default constant if it has one.
4. Add one block in `toConfig`.
5. Add a valid case and an invalid case to the tests first.

New unit formats go in `units.go`.
