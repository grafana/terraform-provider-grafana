resource "grafana_adaptive_traces_policy" "default" {
  for_each = provider::grafana::adaptive_traces_default_policies(5, ["errors", "slow", "unique"])

  name = each.value.name
  type = each.value.type
  body = each.value.body
}
