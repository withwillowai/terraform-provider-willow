# A group provisioned from the identity provider through SCIM.
data "willow_group" "sales" {
  name = "Okta: Sales"
}
