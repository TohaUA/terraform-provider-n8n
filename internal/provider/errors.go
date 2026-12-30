package provider

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// addAPIError reports a failed n8n call. Action completes "Error ...", for
// example "creating the tag".
func addAPIError(diags *diag.Diagnostics, action string, err error) {
	detail := err.Error()
	if feature, ok := client.UnlicensedFeature(err); ok {
		detail += "\n\nThis n8n instance is not licensed for " + feature + "."
		if feature == "feat:folders" {
			detail += " Folders are free, but the instance must be registered for the Community edition first:" +
				" in n8n, open Settings > Usage and plan and request the free activation key."
		}
	} else if client.IsUnauthorized(err) {
		detail += "\n\nn8n rejected the API key. Check that it exists, has not expired and belongs to this instance."
	} else if client.IsForbidden(err) {
		detail += "\n\nThe API key may lack the scope for this operation, or its owner may lack the permission."
	}
	diags.AddError(fmt.Sprintf("Error %s", action), detail)
}

// importHint ends an error about an object that exists already.
func importHint(resourceType, id string) string {
	return fmt.Sprintf("\n\nTo manage it with Terraform, import it: terraform import %s.<name> %s", resourceType, id)
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(quoted, ", ")
}
