package inventory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Evidence belongs to one exact source and CMS snapshot. Checked is an
// operator's quality check, never an authorization to publish.
type Evidence struct {
	Number                           int
	Checksum                         string
	Version, Traditional, Simplified int64
	Checked, AbsenceVerified         bool
}

// PreviewStep has no notification, grant, write or execution capability.
type PreviewStep struct {
	Number              int
	Action, Reason, Key string
}

func Rehearse(rows []Row, evidence []Evidence) ([]PreviewStep, error) {
	proofs := make(map[int]Evidence)
	for _, e := range evidence {
		if e.Number <= 0 || proofs[e.Number].Number != 0 || !digest.MatchString(e.Checksum) || e.Version < 0 || e.Traditional < 0 || e.Simplified < 0 {
			return nil, errSnapshot
		}
		proofs[e.Number] = e
	}
	result := make([]PreviewStep, 0, len(rows))
	for i, r := range rows {
		if r.Number <= 0 || i > 0 && r.Number >= rows[i-1].Number {
			return nil, errSnapshot
		}
		e, ok := proofs[r.Number]
		delete(proofs, r.Number)
		step := PreviewStep{Number: r.Number, Action: "hold"}
		switch {
		case !ok:
			step.Reason = "no-evidence"
		case r.CompareRequired || r.SHA256 != e.Checksum:
			step.Reason = "source-mismatch"
		case !e.Checked:
			step.Reason = "review"
		case r.Action == "missing" && e.AbsenceVerified && e.Version == 0 && e.Traditional == 0 && e.Simplified == 0:
			step.Action = r.Action
		case r.Action == "migrate" && !e.AbsenceVerified && e.Version > 0 && e.Traditional > 0 && e.Simplified > 0:
			step.Action = r.Action
		case r.Action == "derive" && !e.AbsenceVerified && e.Version > 0 && e.Traditional > 0 && e.Simplified == 0:
			step.Action = r.Action
		case r.Action == "add-reading" && !e.AbsenceVerified && e.Version > 0 && e.Traditional == 0 && e.Simplified == 0:
			step.Action = r.Action
		default:
			step.Reason = "cms-review"
		}
		if step.Action != "hold" {
			raw, err := json.Marshal(struct {
				Row      Row
				Evidence Evidence
			}{r, e})
			if err != nil {
				return nil, err
			}
			hash := sha256.Sum256(raw)
			step.Key = hex.EncodeToString(hash[:])
		}
		result = append(result, step)
	}
	if len(proofs) != 0 {
		return nil, errSnapshot
	}
	return result, nil
}
