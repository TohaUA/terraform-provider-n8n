resource "n8n_data_table_row" "poland" {
  data_table_id = n8n_data_table.countries.id

  values = {
    code     = "PL"
    vat_rate = 23
    in_eu    = true
    since    = "2004-05-01"
  }
}
