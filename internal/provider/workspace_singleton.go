package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// Helpers for the resources that exist once per workspace, whose id is the workspace's uid.

// resolveWorkspace returns the uid of the workspace a resource targets: workspaceUID when
// set, else the provider's, else the API key's own.
func resolveWorkspace(ctx context.Context, c *client.Client, workspaceUID string) (string, error) {
	if uid := c.Workspace(workspaceUID); uid != "" {
		return uid, nil
	}
	ws, err := c.GetWorkspace(ctx, "")
	if err != nil {
		return "", err
	}
	if ws == nil {
		return "", fmt.Errorf("the API returned no workspace for the API key")
	}
	return ws.UID, nil
}

// singletonWorkspaceUID is the replace rule of a singleton's workspace_uid: a change
// replaces it, but setting it to the workspace the resource already targets, as after an
// import, does not.
func singletonWorkspaceUID() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		var id types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
		resp.RequiresReplace = !req.StateValue.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.ValueString() != id.ValueString()
	}, "Changing the workspace replaces the resource.", "Changing the workspace replaces the resource.")
}

// importSingleton imports a singleton by its workspace's uid. workspace_uid is set only
// when the uid is not the provider's workspace, so a configuration that leaves it out
// matches.
func importSingleton(ctx context.Context, c *client.Client, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected the workspace's uid.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	if uid, err := resolveWorkspace(ctx, c, ""); err != nil || uid != req.ID {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), req.ID)...)
	}
}
