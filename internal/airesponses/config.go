package airesponses

// OptIn is called only at the composition root. Each operation needs a
// separate explicit model, even if it shares a project and proxy.
func (c *Client) OptIn(getenv func(string) string, workload string) (*Client, error) {
	if PrivateEnabled(getenv, privateOwner[workload]) {
		// Assistant and CMS can cut over independently in the same process.
		legacy := []string{"AZURE_OPENAI_API_KEY", "CMS_OPENAI_API_KEY"}
		if workload == "ASSISTANT" {
			legacy = []string{"STAFF_ASSISTANT_AZURE_API_KEY", "STAFF_ASSISTANT_OPENAI_API_KEY"}
		}
		for _, key := range legacy {
			if getenv(key) != "" {
				return nil, ErrUnavailable
			}
		}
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
