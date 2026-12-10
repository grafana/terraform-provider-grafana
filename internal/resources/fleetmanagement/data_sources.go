package fleetmanagement

import "github.com/grafana/terraform-provider-grafana/v5/internal/common"

var DataSources = []*common.DataSource{
	newCollectorDataSource(),
	newCollectorsDataSource(),
}
