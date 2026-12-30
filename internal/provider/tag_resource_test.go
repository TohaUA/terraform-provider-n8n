package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func tagConfig(name string) string {
	return fmt.Sprintf(`resource "n8n_tag" "t" { name = %q }`, name)
}

func resourceID(s *terraform.State, address string) (string, error) {
	rs, ok := s.RootModule().Resources[address]
	if !ok {
		return "", fmt.Errorf("%s is not in state", address)
	}
	return rs.Primary.ID, nil
}

func emptyPlan() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
}

func TestAccTag_basic(t *testing.T) {
	first, second := randName(), randName()
	sameID := statecheck.CompareValue(compare.ValuesSame())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{
			{
				Config: tagConfig(first),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("n8n_tag.t", tfjsonpath.New("name"), knownvalue.StringExact(first)),
					sameID.AddStateValue("n8n_tag.t", tfjsonpath.New("id")),
				},
			},
			{Config: tagConfig(first), ConfigPlanChecks: emptyPlan()},
			{
				Config: tagConfig(second),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("n8n_tag.t", tfjsonpath.New("name"), knownvalue.StringExact(second)),
					sameID.AddStateValue("n8n_tag.t", tfjsonpath.New("id")),
				},
			},
			{ResourceName: "n8n_tag.t", ImportState: true, ImportStateVerify: true},
		},
	})
}

func TestAccTag_duplicateName(t *testing.T) {
	name := randName()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{{
			Config: tagConfig(name) + fmt.Sprintf(`
				resource "n8n_tag" "dup" {
				  name       = %q
				  depends_on = [n8n_tag.t]
				}`, name),
			ExpectError: regexp.MustCompile(`Tag already exists`),
		}},
	})
}

func TestAccTag_disappears(t *testing.T) {
	name := randName()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{
			{
				Config: tagConfig(name),
				Check: func(s *terraform.State) error {
					id, err := resourceID(s, "n8n_tag.t")
					if err != nil {
						return err
					}
					return testAccClient(t).DeleteTag(context.Background(), id)
				},
				ExpectNonEmptyPlan: true,
			},
			{Config: tagConfig(name)},
			{Config: tagConfig(name), ConfigPlanChecks: emptyPlan()},
		},
	})
}

func TestAccTag_nameTooLong(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{{
			Config:      tagConfig("tfacc-aaaaaaaaaaaaaaaaaaa"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`between 1 and 24`),
		}},
	})
}
