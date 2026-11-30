package app

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

func configureDatabasePool(db *sql.DB, command, override string) error {
	open, idle := 0, 2
	switch {
	case command == "worker":
		open, idle = 2, 1
	case command == "controller", command == "idle-controller", command == "idle-schedule", command == "event-publisher", strings.HasPrefix(command, "billing-pull"):
		open = 4
	case command == "workload-controller":
		open, idle = 8, 4
	case command == "kvm-evacuation-controller":
		open = 2
	}
	if override != "" {
		limit, err := strconv.Atoi(override)
		if err != nil || limit < 1 {
			return errors.New("CLOUD_MANAGER_DB_MAX_OPEN_CONNS must be a positive integer")
		}
		open = limit
	}
	if open > 0 {
		idle = min(idle, open)
	}
	db.SetMaxOpenConns(open)
	db.SetMaxIdleConns(idle)
	return nil
}
