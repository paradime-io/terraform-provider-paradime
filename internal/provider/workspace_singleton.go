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

// resolveWorkspace returns workspaceUID, else the provider's workspace, else the API key's own.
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

// singletonWorkspaceUID replaces on a change of workspace, but not when set to the one already targeted.
func singletonWorkspaceUID() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		var id types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
		resp.RequiresReplace = !req.StateValue.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.ValueString() != id.ValueString()
	}, "Changing the workspace replaces the resource.", "Changing the workspace replaces the resource.")
}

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

// workspaceGone reports whether err means the workspace was deleted. Paradime answers
// MISSING_CAPABILITY for a deleted workspace, so that case reads the workspace by uid.
func workspaceGone(ctx context.Context, c *client.Client, uid string, err error) bool {
	if client.IsNotFound(err) {
		return true
	}
	uid = c.Workspace(uid)
	if !client.HasCode(err, client.CodeMissingCapability) || uid == "" {
		return false
	}
	_, getErr := c.GetWorkspace(ctx, uid)
	return client.IsNotFound(getErr)
}
