package commands

import (
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/governance"
	"with-cloud-manager/app/models"
)

func projectMemberRequest(project *url.URL, command string, args []string, usage error) (projecthttp.Request, error) {
	plan := projecthttp.Request{Target: project.JoinPath("members"), Method: http.MethodGet, Status: http.StatusOK}
	if command == "members" {
		return projectAccessPageRequest(plan, command, args, usage)
	}
	if len(args) == 0 || !models.ValidRequestSegment(args[0]) {
		return projecthttp.Request{}, usage
	}
	plan.Target = plan.Target.JoinPath(url.PathEscape(args[0]))
	if command == "member-get" && len(args) == 1 {
		return plan, nil
	}
	if command != "member-set" || len(args) != 2 || (args[1] != "0" && !validTagRevision(args[1])) {
		return projecthttp.Request{}, usage
	}
	plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[1]), governance.ProjectMemberInputLimit
	return plan, nil
}

func projectAccessPageRequest(plan projecthttp.Request, command string, args []string, usage error) (projecthttp.Request, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	after := flags.String("after", "", "")
	limit := flags.Int("limit", 50, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 100 ||
		(*after != "" && !models.ValidRequestSegment(*after)) {
		return projecthttp.Request{}, usage
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}}
	if *after != "" {
		query.Set("after", *after)
	}
	plan.Target.RawQuery = query.Encode()
	return plan, nil
}
