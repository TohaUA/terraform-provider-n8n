data "n8n_community_packages" "installed" {}

output "outdated" {
  value = [for p in data.n8n_community_packages.installed.packages : p.name if p.update_available != null]
}
