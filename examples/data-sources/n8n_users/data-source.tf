data "n8n_users" "all" {}

output "without_two_factor" {
  value = [for u in data.n8n_users.all.users : u.email if !u.mfa_enabled && !u.pending]
}
