package adaptivetraces

import "github.com/grafana/terraform-provider-grafana/v5/internal/common"

var Resources = []*common.Resource{
	newPolicyResource(),
}
