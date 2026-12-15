package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"with-cloud-manager/app/delivery"
)

func mysqlBinlogCommand(ctx context.Context, command, profile, statusDirectory string, maxAge, maxBacklog time.Duration, out *json.Encoder) error {
	if command == "mysql-binlog-health" {
		health, err := delivery.ReadMySQLArchiveHealth(profile, statusDirectory, time.Now(), maxAge, maxBacklog)
		if err != nil {
			return err
		}
		encodeErr := out.Encode(health)
		if health.Health != "healthy" {
			return errors.Join(encodeErr, fmt.Errorf("MySQL binary log archive health: %s", health.Health))
		}
		return encodeErr
	}
	var receipt delivery.MySQLArchiveReceipt
	var err error
	if statusDirectory == "" {
		receipt, err = delivery.ArchiveMySQLBinlogs(ctx, profile)
	} else {
		receipt, err = delivery.ArchiveMySQLBinlogsWithStatus(ctx, profile, statusDirectory)
	}
	if err != nil {
		return err
	}
	return out.Encode(receipt)
}
