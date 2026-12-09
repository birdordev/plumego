package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

func (a agent) pollContainerReport(ctx context.Context, name string, report ContainerReport, logs bool,
	read func(context.Context) ([]MonitoredContainer, error)) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	sampling, cancel := context.WithTimeout(ctx, 22*time.Second)
	items, sampleErr := read(sampling)
	cancel()
	if sampleErr == nil {
		report.Containers, report.Logs = &items, logs
	}
	report.At = time.Now().UTC().Truncate(time.Microsecond)
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	target := a.target.JoinPath("container-monitor", name, "observation")
	err = projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPut, Status: http.StatusOK, Body: data},
		token, nil, io.Discard, a.transport)
	return errors.Join(err, sampleErr)
}
