data "n8n_data_table" "countries" {
  name = "Countries"
}

data "n8n_data_table_rows" "ukraine" {
  data_table_id = data.n8n_data_table.countries.id
  filter = jsonencode({
    type    = "and"
    filters = [{ columnName = "code", condition = "eq", value = "UA" }]
  })
}
