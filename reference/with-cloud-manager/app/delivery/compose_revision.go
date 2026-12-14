package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxComposeRevisions = 8

var (
	ErrComposeRevisionLimit = errors.New("compose revision limit reached")
	errComposeRevision      = errors.New("invalid compose revision")
	composeRevisionVersion  = regexp.MustCompile(`^cfg-[a-f0-9]{60}$`)
)

type ComposeServiceTuning struct {
	CPUMillis int    `json:"cpu_millis,omitempty"`
	MemoryMiB int    `json:"memory_mib,omitempty"`
	Restart   string `json:"restart,omitempty"`
}

type ComposeTuning struct {
	Web      ComposeServiceTuning `json:"web,omitzero"`
	Database ComposeServiceTuning `json:"database,omitzero"`
	PHP      ComposeServiceTuning `json:"php,omitzero"`
}

type ComposeDraft struct {
	Title  string        `json:"title,omitempty"`
	Tuning ComposeTuning `json:"tuning"`
}

func (t ComposeServiceTuning) valid() bool {
	return (t.CPUMillis == 0 || t.CPUMillis >= 100 && t.CPUMillis <= 32000) &&
		(t.MemoryMiB == 0 || t.MemoryMiB >= 64 && t.MemoryMiB <= 65536) &&
		(t.Restart == "" || t.Restart == "unless-stopped" || t.Restart == "always" || t.Restart == "on-failure" || t.Restart == "no")
}

func (t ComposeTuning) Valid(template string) bool {
	return t.Web.valid() && t.Database.valid() && t.PHP.valid() &&
		(t.Database == (ComposeServiceTuning{}) || template == "" || template == "web-postgres" || template == "lnmp") &&
		(t.PHP == (ComposeServiceTuning{}) || template == "" || template == "lnmp")
}

func (d ComposeDraft) Valid(template string) bool {
	return d.Tuning.Valid(template) && (d.Title == "" || (template == "" || template == "static-site") &&
		len(d.Title) <= 120 && utf8.ValidString(d.Title) && !strings.ContainsAny(d.Title, "\r\n\x00$") && strings.TrimSpace(d.Title) != "")
}

func applyComposeTuning(tuning *ComposeTuning, services map[string]any) {
	if tuning == nil {
		return
	}
	for key, setting := range map[string]ComposeServiceTuning{"web": tuning.Web, "database": tuning.Database, "php": tuning.PHP} {
		service, ok := services[key].(map[string]any)
		if !ok {
			continue
		}
		if setting.CPUMillis != 0 {
			service["cpus"] = strconv.FormatFloat(float64(setting.CPUMillis)/1000, 'f', -1, 64)
		}
		if setting.MemoryMiB != 0 {
			service["mem_limit"] = strconv.Itoa(setting.MemoryMiB) + "m"
		}
		if setting.Restart != "" {
			service["restart"] = setting.Restart
		}
	}
}

func IsComposeRevision(version string) bool { return composeRevisionVersion.MatchString(version) }

func DeriveComposeApplication(base ComposeBundle, draft ComposeDraft) (Application, error) {
	app := base.Application
	if !draft.Valid(app.Template) || IsComposeRevision(app.Version) {
		return Application{}, errComposeRevision
	}
	if draft.Title != "" {
		app.Title = draft.Title
	}
	tuning := ComposeTuning{}
	if app.Tuning != nil {
		tuning = *app.Tuning
	}
	applyServiceTuning := func(base, edit ComposeServiceTuning) ComposeServiceTuning {
		if edit.CPUMillis != 0 {
			base.CPUMillis = edit.CPUMillis
		}
		if edit.MemoryMiB != 0 {
			base.MemoryMiB = edit.MemoryMiB
		}
		if edit.Restart != "" {
			base.Restart = edit.Restart
		}
		return base
	}
	tuning.Web = applyServiceTuning(tuning.Web, draft.Tuning.Web)
	tuning.Database = applyServiceTuning(tuning.Database, draft.Tuning.Database)
	tuning.PHP = applyServiceTuning(tuning.PHP, draft.Tuning.PHP)
	if tuning != (ComposeTuning{}) {
		app.Tuning = &tuning
	}
	identity, err := json.Marshal(app)
	if err != nil {
		return Application{}, err
	}
	app.Version = "cfg-" + sum([]byte("compose-revision-v1\x00" + base.SHA256 + "\x00" + string(identity)))[:60]
	return app, app.Validate()
}

func ReadComposeRevision(base ComposeBundle, root, version string) (ComposeBundle, error) {
	if !IsComposeRevision(version) {
		return ComposeBundle{}, errComposeRevision
	}
	if err := privateDirectory(root); err != nil {
		return ComposeBundle{}, err
	}
	dir := filepath.Join(root, base.Application.Name+"--"+version)
	if _, err := os.Lstat(dir); err != nil {
		return ComposeBundle{}, err
	}
	bundle, err := ReadComposeBundle(filepath.Join(dir, "bundle.json"))
	if err != nil {
		return ComposeBundle{}, err
	}
	var draft ComposeDraft
	draft.Title = bundle.Application.Title
	if bundle.Application.Tuning != nil {
		draft.Tuning = *bundle.Application.Tuning
	}
	expected, err := DeriveComposeApplication(base, draft)
	if err != nil || bundle.Application.Version != version || bundle.Target != base.Target ||
		!reflect.DeepEqual(bundle.Application, expected) {
		return ComposeBundle{}, errors.Join(errComposeRevision, err)
	}
	return bundle, nil
}

func ComposeRevisionVersions(root, project string) (_ []string, retErr error) {
	if err := privateDirectory(root); err != nil {
		return nil, err
	}
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	entries, err := dir.ReadDir(MaxComposeRevisions*4 + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > MaxComposeRevisions*4 {
		return nil, ErrComposeRevisionLimit
	}
	var versions []string
	for _, entry := range entries {
		version, ok := strings.CutPrefix(entry.Name(), project+"--")
		if ok && IsComposeRevision(version) {
			if !entry.IsDir() {
				return nil, errComposeRevision
			}
			versions = append(versions, version)
		}
	}
	if len(versions) > MaxComposeRevisions {
		return nil, ErrComposeRevisionLimit
	}
	slices.Sort(versions)
	return versions, nil
}

func PublishComposeRevision(ctx context.Context, base ComposeBundle, draft ComposeDraft, root string) (_ ComposeBundle, retErr error) {
	opened, lock, err := lockDeliveryDirectory(ctx, root, errComposeRevision)
	if err != nil {
		return ComposeBundle{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), opened.Close()) }()
	app, err := DeriveComposeApplication(base, draft)
	if err != nil {
		return ComposeBundle{}, err
	}
	versions, err := ComposeRevisionVersions(root, app.Name)
	if err != nil {
		return ComposeBundle{}, err
	}
	if len(versions) >= MaxComposeRevisions && !slices.Contains(versions, app.Version) {
		return ComposeBundle{}, fmt.Errorf("%w for project %s", ErrComposeRevisionLimit, app.Name)
	}
	if err := ctx.Err(); err != nil {
		return ComposeBundle{}, err
	}
	return PrepareCompose(app, base.Target, root)
}
