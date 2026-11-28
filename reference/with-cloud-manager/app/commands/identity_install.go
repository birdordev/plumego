package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/identity"
)

const identityInstallUsage = `usage: cloud-manager identity bootstrap < project.json
       cloud-manager identity register-human < identity.json
       cloud-manager identity human-get TENANT PRINCIPAL
       cloud-manager identity human-set TENANT PRINCIPAL REVISION {enable,disable}
       cloud-manager identity tenant-admin-get TENANT PRINCIPAL
       cloud-manager identity tenant-admin-set TENANT PRINCIPAL REVISION {enable,disable}
       cloud-manager identity history TENANT [--after EVENT_ID] [--limit COUNT]`

func ValidIdentityInstallCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "bootstrap", "register-human":
		return len(args) == 1
	case "human-get", "tenant-admin-get":
		return len(args) == 3
	case "human-set", "tenant-admin-set":
		return len(args) == 5
	case "history":
		return len(args) >= 2
	default:
		return false
	}
}

func RunIdentityInstall(parent context.Context, installer identity.IdentityInstaller, args []string, input io.Reader, output io.Writer) error {
	if !ValidIdentityInstallCommand(args) {
		return errors.New(identityInstallUsage)
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	switch args[0] {
	case "tenant-admin-get":
		grant, err := installer.TenantAdmin(ctx, args[1], args[2])
		return writeIdentityInstall(output, grant, err)
	case "human-get":
		state, err := installer.HumanState(ctx, args[1], args[2])
		return writeIdentityInstall(output, state, err)
	case "human-set", "tenant-admin-set":
		revision, err := strconv.ParseInt(args[3], 10, 64)
		if err != nil || (args[4] != "enable" && args[4] != "disable") {
			return identity.ErrIdentityInstallInvalid
		}
		if args[0] == "tenant-admin-set" {
			grant, err := installer.SetTenantAdmin(ctx, args[1], args[2], revision, args[4] == "enable")
			return writeIdentityInstall(output, grant, err)
		}
		state, err := installer.SetHumanState(ctx, args[1], args[2], revision, args[4] == "enable")
		return writeIdentityInstall(output, state, err)
	case "history":
		flags := flag.NewFlagSet("identity history", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		after := flags.Int64("after", 0, "")
		limit := flags.Int("limit", 50, "")
		if flags.Parse(args[2:]) != nil || flags.NArg() != 0 {
			return errors.New(identityInstallUsage)
		}
		history, err := installer.History(ctx, args[1], *after, *limit)
		return writeIdentityInstall(output, history, err)
	}
	bootstrap := args[0] == "bootstrap"
	request, err := readIdentityInstallInput(input, bootstrap)
	if err != nil {
		return err
	}
	if bootstrap {
		result, err := installer.Bootstrap(ctx, request)
		return writeIdentityInstall(output, result, err)
	}
	result, err := installer.RegisterHuman(ctx, request)
	return writeIdentityInstall(output, result, err)
}

func readIdentityInstallInput(input io.Reader, bootstrap bool) (identity.IdentityInstallInput, error) {
	var value identity.IdentityInstallInput
	body, err := projecthttp.ReadInput(input, 4096)
	if err != nil {
		return value, err
	}
	fields := map[string]*string{
		"tenant": &value.Tenant, "principal": &value.Principal, "issuer": &value.Issuer, "subject": &value.Subject,
	}
	if bootstrap {
		fields["project"] = &value.Project
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return value, identity.ErrIdentityInstallInvalid
	}
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		field, known := fields[name]
		if err != nil || !ok || !known || decoder.Decode(field) != nil || *field == "" {
			return identity.IdentityInstallInput{}, identity.ErrIdentityInstallInvalid
		}
		delete(fields, name)
	}
	if len(fields) != 0 {
		return identity.IdentityInstallInput{}, identity.ErrIdentityInstallInvalid
	}
	return value, nil
}

func writeIdentityInstall(output io.Writer, value any, err error) error {
	switch {
	case err == nil:
		return json.NewEncoder(output).Encode(value)
	case errors.Is(err, identity.ErrIdentityInstallInvalid), errors.Is(err, identity.ErrIdentityInstallConflict),
		errors.Is(err, identity.ErrIdentityTenantMissing), errors.Is(err, identity.ErrHumanIdentityMissing),
		errors.Is(err, identity.ErrHumanIdentityStale), errors.Is(err, identity.ErrLastProjectAdmin),
		errors.Is(err, identity.ErrTenantAdminMissing), errors.Is(err, identity.ErrTenantAdminStale):
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("identity provisioning interrupted")
	default:
		return errors.New("identity provisioning storage unavailable")
	}
}
