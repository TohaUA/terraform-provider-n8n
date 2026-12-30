resource "n8n_data_table" "countries" {
  name = "Countries"

  # Renaming a column or changing its type deletes the data in it.
  columns = [
    { name = "code", type = "string" },
    { name = "vat_rate", type = "number" },
    { name = "in_eu", type = "boolean" },
    { name = "since", type = "date" },
  ]
}
