package controller

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	api "github.com/madonnaz/restora/api/v1alpha1"
)

// RulesDigest binds the policy's mandatory checks, independent of extra
// assertions on a manual verification and unrelated scheduling edits.
// A referenced storage must be the same object and generation used to
// bind the job. Empty denotes an unresolved identity and cannot match.
func RulesDigest(p *api.BackupPolicy, storage ...*api.BackupStorage) string {
	var uid string
	var generation int64
	if ref := p.Spec.Storage.Ref; ref != "" {
		if len(storage) != 1 || storage[0] == nil {
			return ""
		}
		st := storage[0]
		if st.Name != string(ref) || st.Namespace != p.Namespace || st.UID == "" || st.Generation < 1 || st.DeletionTimestamp != nil {
			return ""
		}
		uid, generation = string(st.UID), st.Generation
	}
	var checks []api.Check
	var profile api.Name
	if v := p.Spec.Verification; v != nil {
		profile = v.RunnerProfile
		checks = append(checks, v.Checks...)
		for i := range checks {
			if checks[i].Severity == "" {
				checks[i].Severity = "Error"
			}
		}
		sort.Slice(checks, func(i, j int) bool { return checks[i].Name < checks[j].Name })
	}
	b, _ := json.Marshal(struct {
		Source            api.Source
		Storage           api.Storage
		Profile           api.Name
		Checks            []api.Check
		StorageUID        string `json:",omitempty"`
		StorageGeneration int64  `json:",omitempty"`
	}{p.Spec.Source, p.Spec.Storage, profile, checks, uid, generation})
	return fmt.Sprintf("v1:%x", sha256.Sum256(b))
}

func (c *Controller) selectImage(p *plan) error {
	p.RunnerImage = c.image(p.Task.Major)
	if p.RunnerProfile == "" {
		return nil
	}
	image := c.Config.Runners.Profiles[p.RunnerProfile][p.Task.Major]
	if image == "" || p.Task.Major == "percona" {
		return errors.New("RunnerProfileUnavailable")
	}
	p.RunnerImage = image
	return nil
}
