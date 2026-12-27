package configuration

import (
	"encoding/json"
	"strings"

	secrets "github.com/ginsys/shelly-manager/internal/redact"
)

// MaskDifference returns d with its saved secrets masked on both sides: a value under a secret key
// (redact.IsKey), on the way of the difference's path or inside the value. It covers every secret
// key, also one the comparison leaves out today. A yes/no value is no secret and stays.
//
// The comparison itself keeps the real values, for apply and its read-back: the mask is put on what
// leaves the server.
func MaskDifference(d ConfigDifference) ConfigDifference {
	path := strings.Split(d.Path, ".")
	d.Expected, d.Actual = maskDifferenceValue(path, d.Expected), maskDifferenceValue(path, d.Actual)
	return d
}

// maskDifferences masks each difference in place.
func maskDifferences(differences []ConfigDifference) {
	for i := range differences {
		differences[i] = MaskDifference(differences[i])
	}
}

// maskDifferenceValue masks one side of a difference. The value is read back from its JSON text,
// which keeps each number as written. A value that cannot be read so is not sent.
func maskDifferenceValue(path []string, value any) any {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return secrets.Placeholder
	}
	doc, ok := secrets.DecodeJSON(raw)
	if !ok {
		return secrets.Placeholder
	}
	return secrets.MaskAt(path, doc)
}
