package vsphere

// RequestClass 标明请求是否会创建本次会话内需要清理的状态。
type RequestClass uint8

const (
	RequestIdentity RequestClass = iota
	RequestInventory
	RequestLogin
	RequestCreateView
	RequestCleanup
)

func (c *Client) requestClass(method string) RequestClass {
	switch method {
	case "Logout", "DestroyView":
		return RequestCleanup
	case "Login":
		return RequestLogin
	case "CreateContainerView":
		return RequestCreateView
	}
	if c.datacenters == nil {
		return RequestIdentity
	}
	return RequestInventory
}
