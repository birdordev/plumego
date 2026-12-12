package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func collectWebsiteCertificates(ctx context.Context, source websiteCertificateSource) (WebsiteCertificateReport, error) {
	available := false
	report := WebsiteCertificateReport{Source: source.Name, MinimumHours: source.minimumHours(), Available: &available}
	gateway, err := delivery.LoadGateway(source.Profile)
	if err == nil {
		report.Sites, err = gateway.CheckTLS(ctx, time.Duration(report.MinimumHours)*time.Hour)
		if ctx.Err() == nil {
			report.Gateway, report.Version = gateway.Identity()
			available = true
		} else {
			report.Sites = nil
			err = errors.Join(err, ctx.Err())
		}
	}
	report.ObservedAt = time.Now().UTC().Truncate(time.Second)
	return report, err
}

func (a agent) publishWebsiteCertificates(ctx context.Context, source websiteCertificateSource) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	report, probeErr := collectWebsiteCertificates(ctx, source)
	raw, err := json.Marshal(report)
	if err != nil {
		return errors.Join(probeErr, err)
	}
	err = projecthttp.Run(ctx, projecthttp.Request{Target: a.target.JoinPath("website-certificates"),
		Method: http.MethodPut, Status: http.StatusOK, Body: raw}, token, nil, io.Discard, a.transport)
	return errors.Join(probeErr, err)
}
