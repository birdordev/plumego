package commands

import (
	"bytes"
	"context"
	"errors"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
)

func readKVMVerificationRecord[T any](ctx context.Context, base *url.URL, token string, transport *releaseRevisionTransport,
	args []string) (T, error) {
	var result T
	plan, err := kvmapp.PlanKVMRequest(base, args)
	if err != nil {
		return result, errors.New("invalid KVM verification target")
	}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &response, transport); err != nil {
		if transport.hasRejected() {
			return result, errors.New("KVM API build revision was not verified")
		}
		return result, err
	}
	if !models.DecodeUniqueJSONObject(response.Bytes(), &result, false) {
		return result, errors.New("invalid KVM verification response")
	}
	return result, nil
}
