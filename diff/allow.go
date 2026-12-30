package diff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// AllowVersion is the version of the allow file format.
const AllowVersion = "1"

// AllowList holds changes that a team has reviewed and accepted.
type AllowList struct {
	Version string  `json:"version"`
	Allow   []Allow `json:"allow"`
}

// Allow accepts changes with the same Rule, Dataset and Name. The old and new
// values are not compared, so an entry left in the file also covers a later
// change of that kind; Apply warns once an entry matches nothing.
type Allow struct {
	Rule    Rule   `json:"rule"`
	Dataset string `json:"dataset"`
	// Name is the field, index, foreign key or config, as shown in the
	// report. Leave it out for changes to the dataset itself.
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
	// Expires is the last day (UTC) the entry applies, as YYYY-MM-DD.
	Expires string `json:"expires,omitempty"`
}

func (a Allow) String() string {
	s := string(a.Rule) + " on " + a.Dataset
	if a.Name != "" {
		s += " (" + a.Name + ")"
	}
	return s
}

// NewAllowList returns an entry for each change, for a person to complete: the
// reasons are empty, and ReadAllowFile refuses entries without a reason.
func NewAllowList(changes []Change) AllowList {
	l := AllowList{Version: AllowVersion, Allow: []Allow{}}
	for _, c := range changes {
		l.Allow = append(l.Allow, Allow{Rule: c.Rule, Dataset: c.Dataset, Name: c.Name})
	}
	return l
}

// ReadAllowFile reads and validates an allow file. Unknown keys are errors,
// because a misspelt key would silently change what is allowed.
func ReadAllowFile(path string) (AllowList, error) {
	f, err := os.Open(path)
	if err != nil {
		return AllowList{}, err
	}
	defer f.Close()
	var l AllowList
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return AllowList{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return AllowList{}, fmt.Errorf("%s: unexpected data after the JSON object", path)
	}
	if err := l.validate(); err != nil {
		return AllowList{}, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

func (l AllowList) validate() error {
	var errs []error
	if l.Version != AllowVersion {
		errs = append(errs, fmt.Errorf("unsupported version %q (want %q)", l.Version, AllowVersion))
	}
	for i, a := range l.Allow {
		if a.Rule.Severity() == "" {
			errs = append(errs, fmt.Errorf("allow[%d]: unknown rule %q", i, a.Rule))
		}
		if a.Dataset == "" {
			errs = append(errs, fmt.Errorf("allow[%d]: dataset is required", i))
		}
		if a.Reason == "" {
			errs = append(errs, fmt.Errorf("allow[%d]: reason is required", i))
		}
		if a.Expires != "" {
			if _, err := time.Parse(time.DateOnly, a.Expires); err != nil {
				errs = append(errs, fmt.Errorf("allow[%d]: expires must be a date like 2027-01-31, not %q", i, a.Expires))
			}
		}
	}
	return errors.Join(errs...)
}

// Apply marks the changes that l allows on the given day. It returns a
// warning for each entry that has expired or matches nothing.
func (r *Report) Apply(l AllowList, now time.Time) []string {
	today := now.UTC().Format(time.DateOnly)
	var warnings []string
	for _, a := range l.Allow {
		if a.Expires != "" && a.Expires < today {
			warnings = append(warnings, fmt.Sprintf("allow entry expired on %s: %s", a.Expires, a))
			continue
		}
		matched := false
		for i := range r.Changes {
			c := &r.Changes[i]
			if c.Rule == a.Rule && c.Dataset == a.Dataset && c.Name == a.Name {
				c.Allowed = a.Reason
				matched = true
			}
		}
		if !matched {
			warnings = append(warnings, fmt.Sprintf("allow entry matches no change: %s", a))
		}
	}
	return warnings
}
