package client

import "slices"

// Powers in rising order.
var Powers = []string{"normal", "sensitive", "risky"}

// PowerRank is p's place in Powers (-1 for one it doesn't know).
func PowerRank(p string) int { return slices.Index(Powers, p) }

// CapabilityDiff is what a version uses that the one before it didn't, and the reverse.
type CapabilityDiff struct {
	From string `json:"from"`
	// Added are capabilities it uses now and didn't; Removed the reverse; PermissionsAdded the manifest
	// permissions it names now and didn't.
	Added            []UsedCapability `json:"added,omitempty"`
	Removed          []string         `json:"removed,omitempty"`
	PermissionsAdded []string         `json:"permissionsAdded,omitempty"`
	// Escalates is whether the update asks for more than the last: any added sensitive or risky capability, any
	// added permission, or a higher overall power. Hive asks the person again before applying such an update.
	Escalates bool `json:"escalates"`
}

// Diff compares to from (the earlier version's capabilities, labelled fromVersion).
func Diff(fromVersion string, from, to Capabilities) *CapabilityDiff {
	d := &CapabilityDiff{From: fromVersion}
	had := map[string]bool{}
	for _, c := range from.Used {
		had[c.Name] = true
	}
	has := map[string]bool{}
	for _, c := range to.Used {
		has[c.Name] = true
		if !had[c.Name] {
			d.Added = append(d.Added, c)
			if c.Power != "normal" {
				d.Escalates = true
			}
		}
	}
	for _, c := range from.Used {
		if !has[c.Name] {
			d.Removed = append(d.Removed, c.Name)
		}
	}
	for _, p := range to.Permissions {
		if !slices.Contains(from.Permissions, p) {
			d.PermissionsAdded = append(d.PermissionsAdded, p)
			d.Escalates = true
		}
	}
	if PowerRank(to.Power) > PowerRank(from.Power) {
		d.Escalates = true
	}
	return d
}
