package airesponses

// OptIn is called only at the composition root. Each operation needs a
// separate explicit model, even if it shares a project and proxy.
func (c *Client) OptIn(getenv func(string) string, workload string) (*Client, error) {
	if PrivateEnabled(getenv, privateOwner[workload]) {
		return privateClient(getenv, workload)
	}
	if c == nil {
		return nil, ErrUnavailable
	}
	prefix := "CMS_"
	if workload == "ASSISTANT" {
		prefix = "STAFF_ASSISTANT_"
	}
	model := getenv("CMS_OPENAI_" + workload + "_MODEL")
	if model == "" {
		return c, nil
	}
	return c.WithPrimary(getenv(prefix+"OPENAI_PROXY_URL"), getenv(prefix+"OPENAI_API_KEY"), model)
}
