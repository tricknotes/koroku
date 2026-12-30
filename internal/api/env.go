package api

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
)

const (
	maxEnvVars     = 500
	maxEnvValueLen = 64 << 10
)

type envVarJSON struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Public nil keeps what the variable of that key already is; a new
	// variable is a secret.
	Public *bool `json:"public"`
}

type envBody struct {
	Vars []envVarJSON `json:"vars"`
}

// envListJSON is the response shape. Value is nil when values are hidden.
type envListJSON struct {
	Vars []envVarOutJSON `json:"vars"`
	// Removed lists keys that were deleted but are still in the running
	// release.
	Removed []string `json:"removed"`
	// Compared is false when there is no running release to compare with,
	// or it predates the fingerprints (ARCHITECTURE 9.2).
	Compared bool `json:"compared"`
	// ValuesHidden is true when the session is too old to see secrets
	// (ARCHITECTURE 10.3): only public variables carry their value. It is
	// also true when the user's role does not allow seeing any value
	// (ValuesForbidden, ARCHITECTURE 10.7). The keys are always listed.
	ValuesHidden    bool `json:"values_hidden"`
	ValuesForbidden bool `json:"values_forbidden"`
}

type envVarOutJSON struct {
	Key   string  `json:"key"`
	Value *string `json:"value"`
	// Public says that the value is not a secret (ARCHITECTURE 9.12).
	Public bool `json:"public"`
	// Pending is "added" or "changed" when the saved variable differs from
	// the running release, nil otherwise.
	Pending *string `json:"pending"`
}

// envVarPutJSON is the body of PUT /api/apps/{slug}/env/{key}. Key renames
// the variable. Value may be nil when the request renames an existing
// variable or sets Public on one: it keeps its value. Public nil keeps what
// the variable is; a new one is a secret.
type envVarPutJSON struct {
	Key    *string `json:"key"`
	Value  *string `json:"value"`
	Public *bool   `json:"public"`
}

var (
	pendingAdded   = "added"
	pendingChanged = "changed"
)

// handleGetEnv returns the decrypted variables. The UI masks the secret ones
// by default. Without a recent login their values are left out.
func (s *Server) handleGetEnv(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	s.writeEnv(w, r, app)
}

// writeEnv responds with the app's variables and how they differ from the
// running release.
func (s *Server) writeEnv(w http.ResponseWriter, r *http.Request, app store.App) {
	rows, err := s.store.ListEnvVars(r.Context(), app.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var deployed map[string]string
	if app.CurrentDeploymentID != nil {
		deployed, _, err = s.store.DeploymentEnvFingerprints(r.Context(), *app.CurrentDeploymentID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	forbidden := requestLevel(r) < levelManage
	out := envListJSON{
		Vars:            make([]envVarOutJSON, 0, len(rows)),
		Removed:         []string{},
		Compared:        deployed != nil,
		ValuesHidden:    forbidden || !s.recentlyAuthenticated(r),
		ValuesForbidden: forbidden,
	}
	saved := make(map[string]bool, len(rows))
	for _, row := range rows {
		saved[row.Key] = true
		ad := secrets.EnvVarContext(app.ID, row.Key)
		plain, err := s.box.Open(row.ValueEncrypted, ad)
		if err != nil {
			s.internalError(w, r, fmt.Errorf("env var %s of app %s: %w", row.Key, app.Slug, err))
			return
		}
		v := envVarOutJSON{Key: row.Key, Public: row.Public}
		if !forbidden && (row.Public || !out.ValuesHidden) {
			value := string(plain)
			v.Value = &value
		}
		if deployed != nil {
			// The fingerprint reveals nothing about the value, so the
			// difference is shown even while values are hidden.
			switch fp, ok := deployed[row.Key]; {
			case !ok:
				v.Pending = &pendingAdded
			case fp != s.box.Fingerprint(ad, plain):
				v.Pending = &pendingChanged
			}
		}
		out.Vars = append(out.Vars, v)
	}
	for key := range deployed {
		if !saved[key] {
			out.Removed = append(out.Removed, key)
		}
	}
	sort.Strings(out.Removed)
	writeJSON(w, http.StatusOK, out)
}

// checkEnvVar applies the rules every saved variable must meet. The message
// may name the key but never contains the value.
func checkEnvVar(key, value string) (string, bool) {
	switch {
	case !deploy.ValidEnvKey(key):
		return fmt.Sprintf("%q is not a valid variable name (letters, digits and underscores, not starting with a digit)", truncateForError(key)), false
	case strings.HasPrefix(key, deploy.ProvidedEnvPrefix):
		return fmt.Sprintf("%s is reserved: koroku sets variables starting with %s itself", truncateForError(key), deploy.ProvidedEnvPrefix), false
	case len(value) > maxEnvValueLen:
		return fmt.Sprintf("the value of %s is longer than %d bytes", key, maxEnvValueLen), false
	}
	if _, err := deploy.RenderEnvFile(map[string]string{key: value}); err != nil {
		return fmt.Sprintf("the value of %s cannot be written to an env file", key), false
	}
	return "", true
}

// handlePutEnv replaces every variable of the app. The change takes effect
// with the next deployment.
func (s *Server) handlePutEnv(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	var in envBody
	if !decodeJSON(w, r, &in) {
		return
	}
	errs := fieldErrors{}
	if len(in.Vars) > maxEnvVars {
		errs.add("vars", fmt.Sprintf("at most %d variables are allowed", maxEnvVars))
	}
	previous, err := s.store.ListEnvVars(r.Context(), app.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	wasPublic := make(map[string]bool, len(previous))
	for _, row := range previous {
		wasPublic[row.Key] = row.Public
	}
	seen := map[string]bool{}
	rows := make([]store.EnvVar, 0, len(in.Vars))
	for _, v := range in.Vars {
		if seen[v.Key] {
			errs.add("vars", fmt.Sprintf("%s is listed more than once", v.Key))
			continue
		}
		if msg, ok := checkEnvVar(v.Key, v.Value); !ok {
			errs.add("vars", msg)
			continue
		}
		seen[v.Key] = true
		sealed, err := s.box.Seal([]byte(v.Value), secrets.EnvVarContext(app.ID, v.Key))
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		public := wasPublic[v.Key]
		if v.Public != nil {
			public = *v.Public
		}
		rows = append(rows, store.EnvVar{Key: v.Key, ValueEncrypted: sealed, Public: public})
	}
	if len(errs) > 0 {
		writeValidationError(w, errs)
		return
	}
	if err := s.store.ReplaceEnvVars(r.Context(), app.ID, rows); err != nil {
		s.internalError(w, r, err)
		return
	}
	next := make(map[string]string, len(in.Vars))
	for _, v := range in.Vars {
		next[v.Key] = v.Value
	}
	change := s.envReplaceChange(app, previous, next)
	change.Replaced = true
	for _, row := range rows {
		if before, existed := wasPublic[row.Key]; existed {
			change.setPublic(row.Key, before, row.Public)
		}
	}
	sort.Strings(change.MadePublic)
	sort.Strings(change.MadeSecret)
	if !change.empty() {
		s.recordActivity(r, app.ID, actEnvChanged, change)
	}
	s.writeEnv(w, r, app)
}

// envReplaceChange compares the saved variables with the ones replacing
// them. The values are compared in memory only; the result holds keys.
func (s *Server) envReplaceChange(app store.App, previous []store.EnvVar, next map[string]string) envChange {
	change := newEnvChange()
	old := map[string]bool{}
	for _, row := range previous {
		old[row.Key] = true
		value, ok := next[row.Key]
		if !ok {
			change.Removed = append(change.Removed, row.Key)
			continue
		}
		if plain, err := s.box.Open(row.ValueEncrypted, secrets.EnvVarContext(app.ID, row.Key)); err != nil || string(plain) != value {
			change.Changed = append(change.Changed, row.Key)
		}
	}
	for key := range next {
		if !old[key] {
			change.Added = append(change.Added, key)
		}
	}
	sort.Strings(change.Added)
	sort.Strings(change.Changed)
	sort.Strings(change.Removed)
	return change
}

// handlePutEnvVar adds, changes or renames one variable. The change takes
// effect with the next deployment.
func (s *Server) handlePutEnvVar(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	from := r.PathValue("key")
	var in envVarPutJSON
	if !decodeJSON(w, r, &in) {
		return
	}
	key := from
	if in.Key != nil {
		key = *in.Key
	}
	rename := key != from

	rows, err := s.store.ListEnvVars(r.Context(), app.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var current *store.EnvVar
	exists := false
	for i, row := range rows {
		if row.Key == from {
			current = &rows[i]
		}
		if row.Key == key {
			exists = true
		}
	}
	if rename && current == nil {
		writeError(w, http.StatusNotFound, "env_var_not_found", "no such variable")
		return
	}

	var value string
	switch {
	case in.Value != nil:
		value = *in.Value
	case rename || (current != nil && in.Public != nil):
		plain, err := s.box.Open(current.ValueEncrypted, secrets.EnvVarContext(app.ID, from))
		if err != nil {
			s.internalError(w, r, fmt.Errorf("env var %s of app %s: %w", from, app.Slug, err))
			return
		}
		value = string(plain)
	default:
		writeValidationError(w, fieldErrors{"value": "is required"})
		return
	}
	if msg, ok := checkEnvVar(key, value); !ok {
		field := "value"
		if !deploy.ValidEnvKey(key) || strings.HasPrefix(key, deploy.ProvidedEnvPrefix) {
			field = "key"
		}
		writeValidationError(w, fieldErrors{field: msg})
		return
	}
	if rename && exists {
		writeError(w, http.StatusConflict, "env_var_exists", fmt.Sprintf("%s already exists", key))
		return
	}
	if !exists && !rename && len(rows) >= maxEnvVars {
		writeValidationError(w, fieldErrors{"key": fmt.Sprintf("at most %d variables are allowed", maxEnvVars)})
		return
	}

	public := current != nil && current.Public
	if in.Public != nil {
		public = *in.Public
	}

	change := newEnvChange()
	if current != nil {
		change.setPublic(key, current.Public, public)
	}
	switch {
	case rename:
		change.Renamed = append(change.Renamed, envRenameJSON{From: from, To: key})
		if in.Value != nil && !s.envValueEquals(app, *current, value) {
			change.Changed = append(change.Changed, key)
		}
	case current == nil:
		change.Added = append(change.Added, key)
	case !s.envValueEquals(app, *current, value):
		change.Changed = append(change.Changed, key)
	}

	// The ciphertext is bound to the key, so a rename seals the value again.
	sealed, err := s.box.Seal([]byte(value), secrets.EnvVarContext(app.ID, key))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	v := store.EnvVar{Key: key, ValueEncrypted: sealed, Public: public}
	if rename {
		err = s.store.RenameEnvVar(r.Context(), app.ID, from, v)
	} else {
		err = s.store.PutEnvVar(r.Context(), app.ID, v)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "env_var_not_found", "no such variable")
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "env_var_exists", fmt.Sprintf("%s already exists", key))
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	if !change.empty() {
		s.recordActivity(r, app.ID, actEnvChanged, change)
	}
	s.writeEnv(w, r, app)
}

// envValueEquals reports whether a saved variable already holds value.
func (s *Server) envValueEquals(app store.App, saved store.EnvVar, value string) bool {
	plain, err := s.box.Open(saved.ValueEncrypted, secrets.EnvVarContext(app.ID, saved.Key))
	return err == nil && string(plain) == value
}

// handleDeleteEnvVar removes one variable. The change takes effect with the
// next deployment.
func (s *Server) handleDeleteEnvVar(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	key := r.PathValue("key")
	err := s.store.DeleteEnvVar(r.Context(), app.ID, key)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "env_var_not_found", "no such variable")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	change := newEnvChange()
	change.Removed = append(change.Removed, key)
	s.recordActivity(r, app.ID, actEnvChanged, change)
	s.writeEnv(w, r, app)
}

func truncateForError(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}
