# Anyone with an example.com or example.org email joins the workspace on sign-in.
resource "paradime_auto_join_domains" "this" {
  domains = ["example.com", "example.org"]
}
