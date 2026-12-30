package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

var (
	packageNamePattern = regexp.MustCompile(`^(@[a-z0-9][a-z0-9\-._]*/)?n8n-nodes-[a-z0-9\-._]*$`)
	// Build metadata is left out: npm drops it, so n8n would report another version.
	exactVersionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
)

// packageMutex keeps the check for an installed package and the install
// together. n8n installs over a package that it could not load, and does not
// notice two installs of the same package at the same time.
var packageMutex sync.Mutex

type communityPackageResource struct {
	client *client.Client
}

type communityPackageModel struct {
	Name    types.String `tfsdk:"name"`
	Version types.String `tfsdk:"version"`
}

func newCommunityPackageResource() resource.Resource { return &communityPackageResource{} }

func (r *communityPackageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_community_package"
}

func (r *communityPackageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A community package: an npm package with nodes for n8n.\n\n" +
			"By default n8n installs only the packages and versions that it has verified. " +
			"To install others, set `N8N_UNVERIFIED_PACKAGES_ENABLED=true` on the n8n instance. " +
			"Community packages have full access to the machine that n8n runs on.\n\n" +
			"Workflows that use nodes from a package stop working when the package is removed.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "npm package name, such as `n8n-nodes-example` or `@author/n8n-nodes-example`. " +
					"Changing it uninstalls the old package and installs the new one.",
				Validators: []validator.String{stringvalidator.RegexMatches(packageNamePattern,
					"must be an npm package name that starts with n8n-nodes- or @author/n8n-nodes-, without a version")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"version": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Exact version, such as `1.2.3`. Ranges and tags such as `latest` are not accepted, " +
					"because what they stand for changes over time. A newer or older version is installed in place.",
				Validators: []validator.String{stringvalidator.RegexMatches(exactVersionPattern,
					"must be an exact version such as 1.2.3, not a range or a tag such as latest")},
			},
		},
	}
}

func (r *communityPackageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *communityPackageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan communityPackageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	packageMutex.Lock()
	defer packageMutex.Unlock()

	name := plan.Name.ValueString()
	existing, err := r.client.GetPackage(ctx, name)
	if err == nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "The community package is already installed",
			fmt.Sprintf("n8n already has %s %s.%s", name, existing.InstalledVersion, importHint("n8n_community_package", name)))
		return
	}
	if !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "checking whether the community package is installed", err)
		return
	}
	if err := r.client.InstallPackage(ctx, name, plan.Version.ValueString()); err != nil {
		if strings.Contains(err.Error(), "is already installed") {
			err = fmt.Errorf("%w%s", err, importHint("n8n_community_package", name))
		}
		addPackageError(&resp.Diagnostics, "installing the community package", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *communityPackageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state communityPackageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.GetPackage(ctx, state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the community package", err)
		return
	}
	if p.FailedLoading {
		resp.Diagnostics.AddAttributeWarning(path.Root("name"), "The community package is not loaded",
			fmt.Sprintf("n8n lists %s %s as installed but could not load it, so its nodes do not work. "+
				"The n8n log has the reason. Running terraform apply with -replace installs the package again.", p.PackageName, p.InstalledVersion))
	}
	state.Version = types.StringValue(p.InstalledVersion)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *communityPackageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan communityPackageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.UpdatePackage(ctx, plan.Name.ValueString(), plan.Version.ValueString()); err != nil {
		addPackageError(&resp.Diagnostics, "changing the version of the community package", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *communityPackageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state communityPackageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.UninstallPackage(ctx, state.Name.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "uninstalling the community package", err)
	}
}

func (r *communityPackageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}

func addPackageError(diags *diag.Diagnostics, action string, err error) {
	// n8n answers 400 to every refusal, so only the message tells them apart.
	if msg := err.Error(); strings.Contains(msg, "is not vetted for installation") || strings.Contains(msg, "is not verified by n8n") {
		err = fmt.Errorf("%w\n\nBy default n8n installs only packages and versions that it has verified. "+
			"To allow others, set N8N_UNVERIFIED_PACKAGES_ENABLED=true on the n8n instance and restart it", err)
	}
	addAPIError(diags, action, err)
}
