package fleetmanagement

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	collectorv2 "github.com/grafana/fleet-management-api/api/gen/proto/go/collector/v2"
	"github.com/grafana/fleet-management-api/api/gen/proto/go/collector/v2/collectorv2connect"
	"github.com/stretchr/testify/require"
)

type pagedCollectorClient struct {
	collectorv2connect.CollectorServiceClient
	pages      map[string]*collectorv2.ListCollectorsResponse
	seenTokens []string
}

func (c *pagedCollectorClient) ListCollectors(_ context.Context, req *connect.Request[collectorv2.ListCollectorsRequest]) (*connect.Response[collectorv2.ListCollectorsResponse], error) {
	c.seenTokens = append(c.seenTokens, req.Msg.PageToken)
	return connect.NewResponse(c.pages[req.Msg.PageToken]), nil
}

func TestListAllCollectors(t *testing.T) {
	client := &pagedCollectorClient{
		pages: map[string]*collectorv2.ListCollectorsResponse{
			"":   {Collectors: []*collectorv2.Collector{{Id: "a"}, {Id: "b"}}, NextPageToken: "p2"},
			"p2": {Collectors: []*collectorv2.Collector{{Id: "c"}}},
		},
	}

	collectors, err := listAllCollectors(context.Background(), client)
	require.NoError(t, err)

	ids := make([]string, len(collectors))
	for i, c := range collectors {
		ids[i] = c.Id
	}
	require.Equal(t, []string{"a", "b", "c"}, ids)
	require.Equal(t, []string{"", "p2"}, client.seenTokens)
}

func TestListAllCollectorsRepeatedToken(t *testing.T) {
	client := &pagedCollectorClient{
		pages: map[string]*collectorv2.ListCollectorsResponse{
			"":   {Collectors: []*collectorv2.Collector{{Id: "a"}}, NextPageToken: "p2"},
			"p2": {Collectors: []*collectorv2.Collector{{Id: "b"}}, NextPageToken: "p2"},
		},
	}

	_, err := listAllCollectors(context.Background(), client)
	require.ErrorContains(t, err, "same page token")
	require.Equal(t, []string{"", "p2"}, client.seenTokens)
}
