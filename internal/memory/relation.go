package memory

import (
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
)

// standardRelations is the closed catalog of built-in graph relation names.
// Custom relations use the form custom:<label> where label is lowercase
// alphanumeric with optional underscores or hyphens.
var standardRelations = map[string]struct{}{
	"supports":     {},
	"contradicts":  {},
	"supersedes":   {},
	"refines":      {},
	"derived_from": {},
	"relates_to":   {},
	"related_to":   {},
	"depends_on":   {},
	"blocks":       {},
	"precedes":     {},
	"follows":      {},
	"part_of":      {},
	"caused_by":    {},
	"evidences":    {},
	"implements":   {},
	"mentions":     {},
	"documents":    {},
	"same_as":      {},
	"references":   {},
	"links_to":     {},
	"extends":      {},
	"invalidates":  {},
	"clarifies":    {},
	"answers":      {},
	"questions":    {},
	"owns":         {},
	"member_of":    {},
	"applies_to":   {},
	"affects":      {},
	"requires":     {},
	"produces":     {},
	"consumes":     {},
}

const maxCustomRelationLabelLength = 64

func validateRelation(raw string) (string, error) {
	rel, err := requiredToken("relation", raw)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(rel, "custom:") {
		label := strings.TrimPrefix(rel, "custom:")
		if label == "" {
			return "", apperr.Invalid("relation custom:<label> requires a non-empty label")
		}
		if len(label) > maxCustomRelationLabelLength {
			return "", apperr.Invalid("relation custom label must be at most 64 characters")
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
				return "", apperr.Invalid("relation custom label must match [a-z0-9_-]+")
			}
		}
		return rel, nil
	}
	if _, ok := standardRelations[rel]; !ok {
		return "", apperr.Invalid("relation must be a standard relation or custom:<label>")
	}
	return rel, nil
}
