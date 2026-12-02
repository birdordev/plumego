package awsec2

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"with-cloud-manager/internal/provider"
)

const Name = "aws-ec2"

var accountID = regexp.MustCompile(`^[0-9]{12}$`)
var regionName = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)+-[0-9]+$`)

type Config struct {
	Region                      string   `json:"region"`
	RoleARN                     string   `json:"role_arn"`
	ExternalID                  string   `json:"external_id"`
	AllowInstanceDelete         bool     `json:"allow_instance_delete,omitempty"`
	AllowVolumeChanges          bool     `json:"allow_volume_changes,omitempty"`
	AllowNetworkCreation        bool     `json:"allow_network_creation,omitempty"`
	AllowSecurityGroupCreation  bool     `json:"allow_security_group_creation,omitempty"`
	AllowSecurityGroupRules     bool     `json:"allow_security_group_rules,omitempty"`
	AllowSecurityRuleRevocation bool     `json:"allow_security_rule_revocation,omitempty"`
	InstanceCreateSizes         []string `json:"instance_create_sizes,omitempty"`
	SerialConsoleHost           string   `json:"serial_console_host,omitempty"`
}

type Client struct {
	ec2                         *ec2.Client
	identity                    string
	account                     string
	region                      string
	allowInstanceDelete         bool
	allowVolumeChanges          bool
	allowNetworkCreation        bool
	allowSecurityGroupCreation  bool
	allowSecurityGroupRules     bool
	allowSecurityRuleRevocation bool
	instanceCreateSizes         []string
	serial                      *serialConsole
}

func (c *Client) Identity() string { return c.identity }

func Connect(ctx context.Context, profile Config) (*Client, error) {
	return ConnectWithTransport(ctx, profile, nil)
}

// ConnectWithTransport 允许验收器统计实际发出的身份核验、读取和重试请求。
func ConnectWithTransport(ctx context.Context, profile Config, roundTripper http.RoundTripper) (*Client, error) {
	return ConnectWithReadBudget(ctx, profile, roundTripper, nil)
}

// ConnectWithReadBudget 单独计量凭据请求、STS 请求和 EC2 请求。
func ConnectWithReadBudget(ctx context.Context, profile Config, roundTripper http.RoundTripper, beforeRead func(context.Context, bool) error) (*Client, error) {
	role, err := profile.role()
	if err != nil {
		return nil, err
	}
	transport := &http.Client{
		Transport:     roundTripper,
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var identityHTTP, inventoryHTTP aws.HTTPClient = transport, transport
	maxAttempts := 2
	if beforeRead != nil {
		identityHTTP = guardedHTTPClient{base: transport, parent: ctx, check: beforeRead, identity: true}
		inventoryHTTP = guardedHTTPClient{base: transport, parent: ctx, check: beforeRead}
		// 由控制器记录限流和重试时间，保留已完成的分页检查点。
		maxAttempts = 1
	}
	opts := []func(*config.LoadOptions) error{config.WithRegion(profile.Region), config.WithHTTPClient(identityHTTP)}
	if beforeRead != nil {
		opts = append(opts, config.WithRetryMaxAttempts(maxAttempts))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		var denied *readBudgetFailure
		if errors.As(err, &denied) {
			return nil, denied.cause
		}
		return nil, errors.New("cannot load AWS workload credentials")
	}
	// 盘点沿用 SDK 分区端点规则，忽略本地服务地址覆盖。
	return connectWithConfig(ctx, profile, role, aws.Config{
		Region: profile.Region, Credentials: cfg.Credentials, HTTPClient: identityHTTP,
		RetryMaxAttempts: maxAttempts,
	}, func(o *ec2.Options) {
		o.HTTPClient = inventoryHTTP
	})
}

// RemoteIdentity 返回角色声明的账号，连接时仍须向 STS 核对实际身份。
func (profile Config) RemoteIdentity() (string, error) {
	role, err := profile.role()
	if err != nil {
		return "", err
	}
	return role.Partition + ":" + role.AccountID, nil
}

func (profile Config) role() (arn.ARN, error) {
	role, err := arn.Parse(profile.RoleARN)
	if err != nil || !accountID.MatchString(role.AccountID) || role.Service != "iam" ||
		!strings.HasPrefix(role.Resource, "role/") || role.Region != "" ||
		!regionName.MatchString(profile.Region) || profile.ExternalID == "" {
		return arn.ARN{}, errors.New("invalid AWS role profile")
	}
	return role, nil
}

func connectWithConfig(ctx context.Context, profile Config, role arn.ARN, cfg aws.Config, ec2Opts ...func(*ec2.Options)) (*Client, error) {
	serialEndpoint, err := serialAPIEndpoint(role.Partition, profile.Region, profile.SerialConsoleHost)
	if err != nil {
		return nil, err
	}
	sessionName := "cloud-manager-inventory"
	if serialEndpoint != "" {
		sessionName = "cloud-manager-serial-console"
	}
	cfg.Credentials = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), profile.RoleARN,
		func(options *stscreds.AssumeRoleOptions) {
			options.ExternalID = aws.String(profile.ExternalID)
			options.RoleSessionName = sessionName
		}))
	identity, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, translate(ctx, err)
	}
	caller, err := arn.Parse(aws.ToString(identity.Arn))
	roleName := role.Resource[strings.LastIndex(role.Resource, "/")+1:]
	if err != nil || aws.ToString(identity.Account) != role.AccountID ||
		caller.AccountID != role.AccountID || caller.Partition != role.Partition ||
		caller.Service != "sts" || !strings.HasPrefix(caller.Resource, "assumed-role/"+roleName+"/") {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	client := &Client{ec2: ec2.NewFromConfig(cfg, ec2Opts...), identity: role.Partition + ":" + role.AccountID,
		account: role.AccountID, region: profile.Region, allowInstanceDelete: profile.AllowInstanceDelete,
		allowVolumeChanges:          profile.AllowVolumeChanges,
		allowNetworkCreation:        profile.AllowNetworkCreation,
		allowSecurityGroupCreation:  profile.AllowSecurityGroupCreation,
		allowSecurityGroupRules:     profile.AllowSecurityGroupRules,
		allowSecurityRuleRevocation: profile.AllowSecurityRuleRevocation,
		instanceCreateSizes:         append([]string(nil), profile.InstanceCreateSizes...)}
	if serialEndpoint != "" {
		client.serial = &serialConsole{endpoint: serialEndpoint, host: profile.SerialConsoleHost, region: profile.Region,
			credentials: cfg.Credentials, http: cfg.HTTPClient}
	}
	return client, nil
}

func translate(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var denied *readBudgetFailure
	if errors.As(err, &denied) {
		return denied.cause
	}
	var response *smithyhttp.ResponseError
	errors.As(err, &response)
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "AccessDenied", "AccessDeniedException", "UnauthorizedOperation", "AuthFailure", "InvalidClientTokenId", "ExpiredToken":
			return &provider.Failure{Kind: provider.Unauthorized, RemoteAuthorizationDenied: response != nil}
		case "RequestLimitExceeded", "Throttling", "ThrottlingException", "TooManyRequestsException":
			return throttledFailure(response)
		case "InvalidNextToken", "InvalidPaginationToken":
			return &provider.Failure{Kind: provider.ExpiredCursor}
		}
		if strings.HasSuffix(api.ErrorCode(), ".NotFound") {
			return &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		if api.ErrorFault() == smithy.FaultServer {
			return &provider.Failure{Kind: provider.Transient}
		}
	}
	if response != nil {
		switch response.HTTPStatusCode() {
		case http.StatusTooManyRequests:
			return throttledFailure(response)
		case http.StatusUnauthorized, http.StatusForbidden:
			return &provider.Failure{Kind: provider.Unauthorized, RemoteAuthorizationDenied: true}
		case http.StatusNotFound:
			return &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		if response.HTTPStatusCode() >= http.StatusInternalServerError {
			return &provider.Failure{Kind: provider.Transient}
		}
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return &provider.Failure{Kind: provider.Transient}
}

func throttledFailure(response *smithyhttp.ResponseError) *provider.Failure {
	failure := &provider.Failure{Kind: provider.Throttled}
	if response != nil {
		failure.RetryAfter = provider.ParseRetryAfter(response.HTTPResponse().Header.Get("Retry-After"))
	}
	return failure
}
