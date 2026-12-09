// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/maintenance"
)

// ObjectWindows is what the reads of an Integration, a Route and a Team need of internal/maintenance: the active
// Maintenance windows of one object (C-34.FR-21).
type ObjectWindows interface {
	Active(ctx context.Context, objectType, objectID string) (maintenance.ObjectMaintenance, error)
}

// MaintenanceWindows is what the API needs of internal/maintenance: the Maintenance windows (C-34).
type MaintenanceWindows interface {
	ObjectWindows
	List(ctx context.Context, f maintenance.ListFilter) (maintenance.Page, error)
	Get(ctx context.Context, publicID string) (maintenance.Window, error)
	Create(ctx context.Context, r maintenance.Requester, in maintenance.Input) (maintenance.Window, error)
	Update(ctx context.Context, r maintenance.Requester, publicID string, version *int64, in maintenance.Input) (
		maintenance.Window, error)
	Delete(ctx context.Context, r maintenance.Requester, publicID string, version *int64) error
	End(ctx context.Context, r maintenance.Requester, publicID string) (maintenance.Window, error)
}

// maintenanceWindowsCursor is the cursor of the list of Maintenance windows.
const maintenanceWindowsCursor = "maintenance-windows"

// permissionMaintenanceRead reads Maintenance windows, also those of an object on its read.
const permissionMaintenanceRead = auth.Permission(gen.MaintenanceRead)

// maintenanceRequester is who asks for a change of a Maintenance window through the API.
func maintenanceRequester(ctx context.Context) (maintenance.Requester, error) {
	id, err := identity(ctx)
	if err != nil {
		return maintenance.Requester{}, err
	}
	return maintenance.Requester{Actor: id.Actor(), Transport: id.Transport, Address: clientAddress(ctx)}, nil
}

// ListMaintenanceWindows is listMaintenanceWindows: the windows, the latest start first, by object and state.
func (s *Server) ListMaintenanceWindows(ctx context.Context, req gen.ListMaintenanceWindowsRequestObject) (
	gen.ListMaintenanceWindowsResponseObject, error) {
	p := req.Params
	f := maintenance.ListFilter{Limit: pageSize(p.Limit)}
	if p.ObjectType != nil {
		f.ObjectType = string(*p.ObjectType)
	}
	if p.ObjectId != nil {
		f.ObjectID = *p.ObjectId
	}
	if p.State != nil {
		f.State = string(*p.State)
	}
	var after maintenance.Position
	if ok, err := decodeCursor(p.Cursor, maintenanceWindowsCursor, &after); err != nil {
		return nil, err
	} else if ok {
		f.After = &after
	}
	page, err := s.maintenance.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := gen.MaintenanceWindowList{Items: make([]gen.MaintenanceWindow, 0, len(page.Windows))}
	for _, w := range page.Windows {
		out.Items = append(out.Items, maintenanceWindowOf(w))
	}
	out.NextCursor.SetNull()
	if page.Next != nil {
		out.NextCursor.Set(encodeCursor(maintenanceWindowsCursor, *page.Next))
	}
	return gen.ListMaintenanceWindows200JSONResponse(out), nil
}

// CreateMaintenanceWindow is createMaintenanceWindow: a window opened from now or planned.
func (s *Server) CreateMaintenanceWindow(ctx context.Context, req gen.CreateMaintenanceWindowRequestObject) (
	gen.CreateMaintenanceWindowResponseObject, error) {
	r, err := maintenanceRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errBodyMissing
	}
	w, err := s.maintenance.Create(ctx, r, maintenanceInputOf(*req.Body))
	if err != nil {
		return nil, err
	}
	tag, location := etag(w.Version), BasePath+"/maintenance-windows/"+w.PublicID
	return gen.CreateMaintenanceWindow201JSONResponse{Body: maintenanceWindowOf(w),
		Headers: gen.CreateMaintenanceWindow201ResponseHeaders{ETag: &tag, Location: &location}}, nil
}

// GetMaintenanceWindow is getMaintenanceWindow.
func (s *Server) GetMaintenanceWindow(ctx context.Context, req gen.GetMaintenanceWindowRequestObject) (
	gen.GetMaintenanceWindowResponseObject, error) {
	w, err := s.maintenance.Get(ctx, req.MaintenanceWindowId)
	if err != nil {
		return nil, err
	}
	tag := etag(w.Version)
	return gen.GetMaintenanceWindow200JSONResponse{Body: maintenanceWindowOf(w),
		Headers: gen.GetMaintenanceWindow200ResponseHeaders{ETag: &tag}}, nil
}

// UpdateMaintenanceWindow is updateMaintenanceWindow, with If-Match.
func (s *Server) UpdateMaintenanceWindow(ctx context.Context, req gen.UpdateMaintenanceWindowRequestObject) (
	gen.UpdateMaintenanceWindowResponseObject, error) {
	r, err := maintenanceRequester(ctx)
	if err != nil {
		return nil, err
	}
	version, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errBodyMissing
	}
	w, err := s.maintenance.Update(ctx, r, req.MaintenanceWindowId, version, maintenanceInputOf(*req.Body))
	if err != nil {
		return nil, err
	}
	tag := etag(w.Version)
	return gen.UpdateMaintenanceWindow200JSONResponse{Body: maintenanceWindowOf(w),
		Headers: gen.UpdateMaintenanceWindow200ResponseHeaders{ETag: &tag}}, nil
}

// DeleteMaintenanceWindow is deleteMaintenanceWindow, of a planned window, with an optional If-Match.
func (s *Server) DeleteMaintenanceWindow(ctx context.Context, req gen.DeleteMaintenanceWindowRequestObject) (
	gen.DeleteMaintenanceWindowResponseObject, error) {
	r, err := maintenanceRequester(ctx)
	if err != nil {
		return nil, err
	}
	version, err := optionalVersion(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := s.maintenance.Delete(ctx, r, req.MaintenanceWindowId, version); err != nil {
		return nil, err
	}
	return gen.DeleteMaintenanceWindow204Response{}, nil
}

// EndMaintenanceWindow is endMaintenanceWindow: an active window closed now.
func (s *Server) EndMaintenanceWindow(ctx context.Context, req gen.EndMaintenanceWindowRequestObject) (
	gen.EndMaintenanceWindowResponseObject, error) {
	r, err := maintenanceRequester(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.maintenance.End(ctx, r, req.MaintenanceWindowId)
	if err != nil {
		return nil, err
	}
	tag := etag(w.Version)
	return gen.EndMaintenanceWindow200JSONResponse{Body: maintenanceWindowOf(w),
		Headers: gen.EndMaintenanceWindow200ResponseHeaders{ETag: &tag}}, nil
}

// maintenanceInputOf is a window as internal/maintenance takes it: the times as given, with their offsets.
func maintenanceInputOf(b gen.MaintenanceWindowInput) maintenance.Input {
	return maintenance.Input{Object: maintenance.ObjectInput{Type: string(b.Object.Type), ID: b.Object.Id},
		Start: b.Start, End: b.End, Reason: b.Reason, UrgentPasses: b.UrgentPasses}
}

// maintenanceWindowOf is the API form of a window, its times in UTC.
func maintenanceWindowOf(w maintenance.Window) gen.MaintenanceWindow {
	tag := etag(w.Version)
	out := gen.MaintenanceWindow{Id: w.PublicID, Start: w.Start.UTC(), End: w.End.UTC(), Reason: w.Reason,
		UrgentPasses: w.UrgentPasses, State: gen.MaintenanceWindowState(w.State), CreatedAt: w.CreatedAt.UTC(),
		KeptBackCount: int(w.KeptBackCount), Etag: &tag,
		Object: gen.MaintenanceWindowObject{Type: gen.MaintenanceObjectType(w.Object.Type), Id: w.Object.PublicID,
			Name: w.Object.Name},
		CreatedBy: gen.ActorRef{Kind: gen.ActorRefKind(w.CreatedBy.Kind), Id: w.CreatedBy.PublicID,
			Name: w.CreatedBy.Name, Deactivated: w.CreatedBy.Deactivated}}
	if w.CreatedBy.Login != "" {
		login := w.CreatedBy.Login
		out.CreatedBy.Login = &login
	}
	out.ClosedAt = nullableTime(w.ClosedAt)
	return out
}

// objectMaintenance is the maintenance of the object objectID of objectType on its read: its active windows and the
// Alert Groups they keep back, for a caller who holds maintenance:read, and nil otherwise.
func (s *Server) objectMaintenance(ctx context.Context, objectType, objectID string) (*gen.ObjectMaintenance,
	error) {
	if s.maintenance == nil {
		return nil, nil
	}
	if id, ok := auth.IdentityFrom(ctx); !ok || !id.Can(permissionMaintenanceRead) {
		return nil, nil
	}
	m, err := s.maintenance.Active(ctx, objectType, objectID)
	if err != nil {
		return nil, err
	}
	out := &gen.ObjectMaintenance{Windows: make([]gen.MaintenanceWindow, len(m.Windows)),
		KeptBackCount: int(m.KeptBackCount)}
	for i, w := range m.Windows {
		out.Windows[i] = maintenanceWindowOf(w)
	}
	return out, nil
}
