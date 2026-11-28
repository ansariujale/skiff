package appconfig

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// minMemoryBytes is Docker's own lower limit; Docker rejects anything smaller.
const minMemoryBytes = 6 * 1024 * 1024

// parseCPU turns "0.5" into Docker's NanoCPUs (0.5 CPU = 500,000,000).
func parseCPU(s string) (int64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number (examples: 0.5, 1, 2)", s)
	}
	// WHY the IsInf check: ParseFloat accepts "Inf". NaN fails f > 0 on its own.
	if !(f > 0) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("must be a number greater than 0, got %q", s)
	}
	return int64(math.Round(f * 1e9)), nil
}

// parseMemory turns Docker-style sizes into bytes: "512m", "1g", "1024k", "8388608b",
// or a plain number of bytes. Units are binary (k = 1024), as in `docker run --memory`.
func parseMemory(s string) (int64, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	multiplier := int64(1)
	if v != "" {
		switch v[len(v)-1] {
		case 'b':
			v = v[:len(v)-1]
		case 'k':
			multiplier, v = 1<<10, v[:len(v)-1]
		case 'm':
			multiplier, v = 1<<20, v[:len(v)-1]
		case 'g':
			multiplier, v = 1<<30, v[:len(v)-1]
		}
	}

	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a size (examples: 256m, 1g, 512k)", s)
	}
	if n > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("%q is too large", s)
	}
	bytes := n * multiplier
	if bytes < minMemoryBytes {
		return 0, fmt.Errorf("%q is below Docker's minimum of 6m", s)
	}
	return bytes, nil
}
