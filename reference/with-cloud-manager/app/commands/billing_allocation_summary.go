package commands

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	billinghttp "with-cloud-manager/app/handlers/billing"
)

func planProjectAllocationSummaryRequest(target *url.URL, args []string) (projecthttp.Request, error) {
	usage := errors.New(billingClientUsage)
	flags := flag.NewFlagSet("billing allocation-summary", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	provider := flags.String("provider", "", "")
	afterAccount := flags.String("after-account", "", "")
	afterCenter := flags.String("after-center", "", "")
	limit := flags.Int("limit", 50, "")
	if flags.Parse(args[6:]) != nil || flags.NArg() != 0 {
		return projecthttp.Request{}, usage
	}
	query := url.Values{"period": {args[3]}, "source": {args[4]}, "currency": {args[5]}, "limit": {strconv.Itoa(*limit)}}
	for key, value := range map[string]string{"provider": *provider, "after_account": *afterAccount, "after_center": *afterCenter} {
		if value != "" {
			query.Set(key, value)
		}
	}
	route := target.JoinPath("allocation-summary")
	route.RawQuery = query.Encode()
	if _, err := billinghttp.ProjectAllocationSummaryQuery(args[1], args[2], route.RawQuery); err != nil {
		return projecthttp.Request{}, usage
	}
	return projecthttp.Request{Target: route, Method: http.MethodGet, Status: http.StatusOK}, nil
}
