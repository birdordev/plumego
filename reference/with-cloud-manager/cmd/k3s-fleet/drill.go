package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"with-cloud-manager/app/fleet"
)

type drillFlags struct {
	scenario  *string
	baseline  *string
	failure   *string
	recovered *string
	recovery  *time.Duration
	apiReadMS *int64
	require20 *bool
}

func addDrillFlags(flags *flag.FlagSet) drillFlags {
	return drillFlags{
		scenario:  flags.String("scenario", "", "server-loss, agent-loss or connector-loss"),
		baseline:  flags.String("baseline", "", "drill baseline capture"),
		failure:   flags.String("failure", "", "capture during the failure"),
		recovered: flags.String("recovered", "", "capture after recovery"),
		recovery:  flags.Duration("max-recovery", 0, "approved maximum observed recovery duration"),
		apiReadMS: flags.Int64("max-api-read-ms", 0, "approved maximum sampled API read latency"),
		require20: flags.Bool("require-20", false, "require a 20-node production fleet"),
	}
}

func (opts drillFlags) check(plan fleet.Plan, target string, out *json.Encoder) error {
	files := []string{*opts.baseline, *opts.failure, *opts.recovered}
	var data [3]fleet.DrillSample
	for i, path := range files {
		value, err := loadDrillCapture(path)
		if err != nil {
			return err
		}
		data[i] = value
	}
	report, err := fleet.CheckDrill(plan, *opts.scenario, target, *opts.recovery, *opts.apiReadMS, *opts.require20, data[0], data[1], data[2])
	return errors.Join(out.Encode(report), err)
}

func loadDrillCapture(path string) (_ fleet.DrillSample, retErr error) {
	meta, err := os.Stat(path)
	if err != nil {
		return fleet.DrillSample{}, err
	}
	if !meta.Mode().IsRegular() || meta.Size() > 256<<10 {
		return fleet.DrillSample{}, errors.New("regular drill capture up to 256 KiB required")
	}
	file, err := os.Open(path)
	if err != nil {
		return fleet.DrillSample{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, 256<<10+1))
	if err != nil {
		return fleet.DrillSample{}, err
	}
	if len(data) > 256<<10 {
		return fleet.DrillSample{}, errors.New("cannot read drill capture")
	}
	return fleet.ReadDrillSample(data)
}
