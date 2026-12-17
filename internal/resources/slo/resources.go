package slo

import (
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
)

var DataSources = []*common.DataSource{
	makeDatasourceSlo(),
}

var Resources = []*common.Resource{
	makeResourceSlo(),
}
