data "willow_group" "sales" {
  name = "Okta: Sales"
}

resource "willow_group_toolkit" "sales_triage" {
  group_id   = data.willow_group.sales.id
  toolkit_id = willow_toolkit.triage.id
}
