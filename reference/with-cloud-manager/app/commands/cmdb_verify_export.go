package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
)

func cmdbVerifyExport(parent context.Context, args []string, address string, out io.Writer) error {
	if len(args) != 4 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return errors.New(cmdbUsage)
	}
	base, err := cmdbSource(address)
	if err != nil {
		return err
	}
	file, err := openCMDBExportFile(args[3])
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	key := cmdb.MirrorKey{Source: base.String(), Scope: cmdb.Project{Tenant: args[1], Project: args[2]}}
	report, err := cmdb.VerifyExport(ctx, key, file)
	if err != nil {
		return cmdbCommandError(err)
	}
	return json.NewEncoder(out).Encode(report)
}

func openCMDBExportFile(path string) (*os.File, error) {
	unavailable := errors.New("CMDB export file is unavailable")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, unavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, unavailable
	}
	return file, nil
}
