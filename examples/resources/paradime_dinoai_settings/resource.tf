# Let DinoAI run SQL queries against the warehouse.
resource "paradime_dinoai_settings" "this" {
  sql_query_tool_enabled = true
}
