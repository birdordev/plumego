package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func (r nativeLNMPRelease) retirementState(ctx context.Context, units *os.Root, uuid string) ([]string, error) {
	if err := r.verifyInstalled(units); err != nil {
		return nil, err
	}
	actual, err := nativeRetirementMySQLUUID(r.site.MySQLData)
	if err != nil || actual != uuid {
		return nil, errors.Join(errors.New("native retirement MySQL data directory differs from recovery point"), err)
	}
	instances := make([]string, len(r.units))
	for i, unit := range r.units {
		fields, err := readLNMPUnitRuntime(ctx, unit)
		if err != nil {
			return nil, err
		}
		if fields["UnitFileState"] != "disabled" {
			return nil, fmt.Errorf("disable %s at boot before site retirement", unit)
		}
		switch {
		case fields["ActiveState"] == "inactive" && fields["SubState"] == "dead":
		case fields["ActiveState"] == "active" && fields["SubState"] == "running" && machineIDPattern.MatchString(fields["InvocationID"]):
			instances[i] = sum([]byte("native-lnmp-retirement\x00" + unit + "\x00" + fields["InvocationID"]))
		default:
			return nil, fmt.Errorf("cannot verify retirement state of %s", unit)
		}
	}
	return instances, nil
}

func nativeRetirementMySQLUUID(dir string) (_ string, retErr error) {
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() || before.Mode().Perm()&0022 != 0 {
		return "", errors.Join(errGatewayRetirement, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(before, actual) {
		return "", errors.Join(errGatewayRetirement, err)
	}
	meta, err := root.Lstat("auto.cnf")
	if err != nil || !meta.Mode().IsRegular() || meta.Mode().Perm()&0022 != 0 || meta.Size() > 1024 {
		return "", errors.Join(errGatewayRetirement, err)
	}
	file, err := openWorkspaceReadOnly(root, "auto.cnf")
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	current, err := file.Stat()
	if err != nil || !os.SameFile(meta, current) {
		return "", errors.Join(errGatewayRetirement, err)
	}
	body, err := io.ReadAll(io.LimitReader(file, 1025))
	if err != nil || int64(len(body)) != meta.Size() {
		return "", errors.Join(errGatewayRetirement, err)
	}
	section, entry, ok := strings.Cut(strings.TrimSpace(string(body)), "\n")
	key, id, assignment := strings.Cut(entry, "=")
	if !ok || section != "[auto]" || !assignment || key != "server-uuid" && key != "server_uuid" ||
		!validNativeMySQLUUID(id) {
		return "", errGatewayRetirement
	}
	return id, nil
}
