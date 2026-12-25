package checks

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
)

// Digest identifies the checks actually run, without publishing SQL text.
func Digest(rules []Check) string {
	data := append([]Check(nil), rules...)
	sort.Slice(data, func(i, j int) bool { return data[i].Name < data[j].Name })
	for i := range data {
		if data[i].Severity == "" {
			data[i].Severity = "Error"
		}
	}
	b, _ := json.Marshal(data)
	return fmt.Sprintf("v1:%x", sha256.Sum256(b))
}
