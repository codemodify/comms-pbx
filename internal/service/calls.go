package service

import (
	"context"
	"slices"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Calls implements pbxapi.Calls.
func (thisRef *Service) Calls() pbxapi.Calls { return callsAPI{thisRef} }

type callsAPI struct{ *Service }

// extensions are the extensions a user owns, for whom calls are filtered;
// nil for staff, who see every call of their tenant.
func (thisRef callsAPI) extensions(ctx context.Context, p principal, tenantID string) ([]string, error) {
	if p.sees(tenantID) {
		return nil, nil
	}
	if p.role != pbxapi.RoleUser || tenantID != p.tenantID {
		return nil, pbxapi.ErrForbidden
	}
	objects, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindExtension)
	if err != nil {
		return nil, err
	}
	mine := []string{}
	for _, o := range objects {
		if o.Extension.UserID == p.user.ID {
			mine = append(mine, o.ID)
		}
	}
	return mine, nil
}

func (thisRef callsAPI) List(ctx context.Context, in pbxapi.CallQuery) ([]pbxapi.CallRecord, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if in.TenantID == "" {
		in.TenantID = p.tenantID
	}
	extensions, err := thisRef.extensions(ctx, p, in.TenantID)
	if err != nil {
		return nil, err
	}
	if in.ExtensionID != "" {
		if extensions != nil && !slices.Contains(extensions, in.ExtensionID) {
			return nil, pbxapi.ErrForbidden
		}
		extensions = []string{in.ExtensionID}
	}
	return thisRef.store.Calls(ctx, in.TenantID, extensions, in.Limit, in.Before)
}

func (thisRef callsAPI) Get(ctx context.Context, id string) (pbxapi.CallRecord, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.CallRecord{}, err
	}
	c, err := thisRef.store.Call(ctx, id)
	if err != nil {
		return pbxapi.CallRecord{}, err
	}
	extensions, err := thisRef.extensions(ctx, p, c.TenantID)
	if err != nil || (extensions != nil && !slices.Contains(extensions, c.ExtensionID) && !slices.Contains(extensions, c.AnsweredBy)) {
		return pbxapi.CallRecord{}, pbxapi.ErrNotFound
	}
	return c, nil
}
