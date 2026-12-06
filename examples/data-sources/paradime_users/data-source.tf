# The workspace's members and pending invitations.
data "paradime_users" "current" {
  statuses = ["ACTIVE", "INVITED"]
}

output "admins" {
  value = [for u in data.paradime_users.current.users : u.email if u.account_type == "ADMIN"]
}
