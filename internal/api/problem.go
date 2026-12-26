// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/oidc"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/schedules"
	"github.com/muster-io/muster/internal/teams"
	"github.com/muster-io/muster/internal/tokens"
	"github.com/muster-io/muster/internal/totp"
	"github.com/muster-io/muster/internal/users"
)

// problemBase is where the problem type URIs live (x-problem-types).
const problemBase = "https://muster-io.github.io/muster/problems/"

// The problem types of x-problem-types that this package answers with.
const (
	typeValidationFailed     = "validation-failed"
	typeUnauthenticated      = "unauthenticated"
	typeForbidden            = "forbidden"
	typeNotFound             = "not-found"
	typeMethodNotAllowed     = "method-not-allowed"
	typeConflict             = "conflict"
	typeCommandRefused       = "command-refused"
	typeDefaultRoute         = "default-route-immutable"
	typeRouteHasOpenGroups   = "route-has-open-alert-groups"
	typeGone                 = "gone"
	typePreconditionFailed   = "precondition-failed"
	typePreconditionRequired = "precondition-required"
	typePayloadTooLarge      = "payload-too-large"
	typeRateLimited          = "rate-limited"
	typeInteractiveExhausted = "interactive-budget-exhausted"
	typeInternal             = "internal"
	typeNotImplemented       = "not-implemented"
)

// The codes of x-problem-codes that this package answers with: problem codes, then the codes of errors[].
const (
	codeInvalidCredentials    = "invalid_credentials" //nolint:gosec // G101: a problem code, not a credential
	codeSessionExpired        = "session_expired"
	codeCSRFInvalid           = "csrf_invalid"
	codeSessionRequired       = "session_required"
	codeTOTPRequired          = "totp_required"
	codeTOTPEnrolmentRequired = "totp_enrolment_required"
	codeLocalUserOnly         = "local_user_only"
	codeNameTaken             = "name_taken"
	codeLastAdmin             = "last_admin"
	codeLinkExpired           = "link_expired"
	codeLinkUsed              = "link_used"
	codeTOTPAlreadyEnrolled   = "totp_already_enrolled"
	codeTOTPNotEnrolled       = "totp_not_enrolled"
	codeTOTPNotStarted        = "totp_enrolment_not_started"
	codeTOTPNotPending        = "totp_not_pending"
	codeOIDCNotEnabled        = "oidc_not_enabled"
	codeOIDCSessionEnded      = "oidc_session_ended"
	codeOIDCAlreadyLinked     = "oidc_already_linked"
	codeOIDCNotLinked         = "oidc_not_linked"
	codeRoleLocked            = "role_locked"
	codeServiceAccountDenied  = "service_account_not_allowed"
	codeOIDCRecheckRequired   = "oidc_recheck_required"
	codeBuiltinImmutable      = "builtin_immutable"
	codeProfileImpactRequired = "profile_impact_required"
	codeTestTargetChanged     = "message_test_target_changed"
	codeTestTargetUnavailable = "message_test_target_unavailable"
	codeSuggestionObsolete    = "suggestion_obsolete"
	codeInUse                 = "in_use"
	codeCheckFailed           = "destination_check_failed"
	codeSlugTaken             = "slug_taken"
	codeTeamInUse             = "team_in_use"
	codeNotInTeam             = "not_in_team"
	codeScheduleInUse         = "schedule_in_use"
	codeChainInUse            = "chain_in_use"
	codeOverrideEnded         = "override_ended"
	codeWindowEnded           = "maintenance_window_ended"
	codeWindowActive          = "maintenance_window_active"
	codeWindowPlanned         = "maintenance_window_planned"
	codeGroupsNotListed       = "groups_not_listed"
	codeTeamMentionsChanged   = "team_mentions_changed"

	fieldRequired      = "required"
	fieldInvalidFormat = "invalid_format"
	fieldTooShort      = "too_short"
	fieldTooLong       = "too_long"
	fieldUnsupported   = "unsupported"
	fieldUnknownID     = "unknown_id"
	// fieldGroupMentionsUnsupported is a Team mention for a Connection that cannot mention a group (C-25.FR-8), which
	// internal/teams refuses with teams.CodeGroupMentionsUnsupported.
	fieldGroupMentionsUnsupported = teams.CodeGroupMentionsUnsupported
	// fieldObjectBuiltin is a Maintenance window on the built-in "Muster" Integration (C-34.FR-3), which
	// internal/maintenance refuses with maintenance.CodeObjectBuiltin.
	fieldObjectBuiltin = maintenance.CodeObjectBuiltin
)

const (
	contentTypeProblem       = "application/problem+json"
	retryAfterHeader         = "Retry-After"
	detailValidationFailed   = "The request is not valid."
	detailSemanticValidation = "A field is semantically invalid."
)

var titles = map[string]string{
	typeValidationFailed:     "Validation failed",
	typeUnauthenticated:      "Unauthenticated",
	typeForbidden:            "Forbidden",
	typeNotFound:             "Not found",
	typeMethodNotAllowed:     "Method not allowed",
	typeConflict:             "Conflict",
	typeCommandRefused:       "Command refused",
	typeDefaultRoute:         "Default route immutable",
	typeRouteHasOpenGroups:   "Route has open Alert Groups",
	typeGone:                 "Gone",
	typePreconditionFailed:   "Precondition failed",
	typePreconditionRequired: "Precondition required",
	typePayloadTooLarge:      "Payload too large",
	typeRateLimited:          "Rate limited",
	typeInteractiveExhausted: "Messenger is busy",
	typeGatewayRefused:       "Notification gateway refused",
	typeInternal:             "Internal error",
	typeNotImplemented:       "Not implemented",
}

// Problem is an RFC 9457 problem as an error: handlers and middleware return it, and writeProblem answers it.
type Problem struct {
	Status     int
	Type       string
	Code       string
	Detail     string
	Errors     []gen.ProblemError
	RetryAfter int
	// OpenAlertGroupCount is set on route-has-open-alert-groups.
	OpenAlertGroupCount int64
	// RelatedAlertGroup is set on a refusal that names another Alert Group.
	RelatedAlertGroup *gen.AlertGroupRef
	// LinkRules is set on the in_use refusal of a Lookup table: the Link rules that read it.
	LinkRules []gen.EntityRef
	// InUseBy is set on team_in_use, schedule_in_use and chain_in_use: the objects that hold the resource.
	InUseBy []gen.InUseRef
	// AttemptsRemaining is set on link_code_invalid and contact_code_invalid: the codes the link request or the contact
	// still takes.
	AttemptsRemaining *int
	// GatewayClass is set on gateway-refused: how the Notification gateway refused.
	GatewayClass *gen.ProblemGatewayClass
}

func (p *Problem) Error() string {
	if p.Code != "" {
		return p.Type + " (" + p.Code + ")"
	}
	return p.Type
}

func problem(status int, typ, code, detail string) *Problem {
	return &Problem{Status: status, Type: typ, Code: code, Detail: detail}
}

// inUseProblem is the in_use problem of a Lookup table, with the Link rules that read it in link_rules and the
// detail when the error names them.
func inUseProblem(err error) *Problem {
	p := problem(http.StatusConflict, typeConflict, codeInUse,
		"A Link rule reads this Lookup table; change the rule before deleting or renaming the table.")
	e, ok := errors.AsType[*links.InUseError](err)
	if !ok || len(e.Rules) == 0 {
		return p
	}
	names := make([]string, len(e.Rules))
	p.LinkRules = make([]gen.EntityRef, len(e.Rules))
	for i, r := range e.Rules {
		names[i] = strconv.Quote(r.Name)
		p.LinkRules[i] = gen.EntityRef{Id: r.PublicID, Name: r.Name}
	}
	p.Detail = "These Link rules read this Lookup table: " + strings.Join(names, ", ") +
		"; change them before deleting or renaming the table."
	return p
}

// heldProblem is a 409 conflict with code whose detail names the objects that hold the resource, listed in in_use_by;
// without them it is the detail alone.
func heldProblem(code, detail, named string, held []gen.InUseRef) *Problem {
	p := problem(http.StatusConflict, typeConflict, code, detail)
	if len(held) == 0 {
		return p
	}
	names := make([]string, len(held))
	for i, h := range held {
		names[i] = strconv.Quote(h.Name)
	}
	p.InUseBy = held
	p.Detail = named + strings.Join(names, ", ") + "."
	return p
}

// teamInUseProblem is the team_in_use refusal of a Team that has Schedules, which in_use_by names.
func teamInUseProblem(err error) *Problem {
	var held []gen.InUseRef
	if e, ok := errors.AsType[*teams.InUseError](err); ok {
		for _, h := range e.Holders {
			held = append(held, gen.InUseRef{Type: gen.InUseRefType(h.Type), Id: h.PublicID, Name: h.Name})
		}
	}
	return heldProblem(codeTeamInUse,
		"The Team has Schedules or owns Escalation chains; delete them or give them another Team first.",
		"Delete these Schedules and Escalation chains of the Team, or give them another Team, first: ", held)
}

// chainInUseProblem is the chain_in_use refusal of an Escalation chain that Routes or Teams name, which in_use_by
// names.
func chainInUseProblem(err error) *Problem {
	var held []gen.InUseRef
	if e, ok := errors.AsType[*escalation.InUseError](err); ok {
		for _, h := range e.Holders {
			held = append(held, gen.InUseRef{Type: gen.InUseRefType(h.Type), Id: h.PublicID, Name: h.Name})
		}
	}
	return heldProblem(codeChainInUse, "Routes or Teams name this Escalation chain; remove it from them first.",
		"These Routes and Teams name this Escalation chain; remove it from them first: ", held)
}

// scheduleInUseProblem is the schedule_in_use refusal of a Schedule that Escalation steps name.
func scheduleInUseProblem(err error) *Problem {
	var held []gen.InUseRef
	if e, ok := errors.AsType[*schedules.InUseError](err); ok {
		for _, r := range e.Referrers {
			held = append(held, gen.InUseRef{Type: gen.InUseRefType(r.Type), Id: r.PublicID, Name: r.Name})
		}
	}
	return heldProblem(codeScheduleInUse, "Escalation steps name this Schedule; change them first.",
		"Escalation steps of these chains name this Schedule; change them first: ", held)
}

// checkFailedProblem is the 422 of a save that its Destination check refused: one item per failing check at the field
// it concerns, with the check's message as its detail, its code as check_code and, with missing_scope, the scopes the
// bot token lacks as missing_scopes.
func checkFailedProblem(c *destinations.CheckFailedError) *Problem {
	p := problem(http.StatusUnprocessableEntity, typeValidationFailed, "", detailSemanticValidation)
	for _, it := range c.Items {
		detail := it.Message
		item := gen.ProblemError{Pointer: it.Pointer, Code: codeCheckFailed, Detail: &detail}
		if it.Code != "" {
			item.CheckCode.Set(gen.NullableDestinationCheckCode(it.Code))
		}
		if len(it.MissingScopes) > 0 {
			scopes := slices.Clone(it.MissingScopes)
			item.MissingScopes = &scopes
		}
		p.Errors = append(p.Errors, item)
	}
	return p
}

// forbidden is the 403 of a missing Permission, from the middleware or from the dispatcher of a Command.
func forbidden[P ~string](perms ...P) *Problem {
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = string(p)
	}
	return problem(http.StatusForbidden, typeForbidden, "", "This needs the Permission "+strings.Join(names, " or ")+".")
}

// fieldProblem is a validation-failed problem with one item: 400 for a malformed request, 422 for a field that is
// semantically invalid.
func fieldProblem(status int, pointer, code, detail string) *Problem {
	p := problem(status, typeValidationFailed, "", detailValidationFailed)
	if status == http.StatusUnprocessableEntity {
		p.Detail = detailSemanticValidation
	}
	p.Errors = []gen.ProblemError{{Pointer: pointer, Code: code, Detail: &detail}}
	return p
}

// positive is n for an optional field that is set when positive, such as the line and column of a template error.
func positive(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}

var (
	errNotImplemented = problem(http.StatusNotImplemented, typeNotImplemented, "",
		"This build does not implement the operation yet.")
	errNotFound         = problem(http.StatusNotFound, typeNotFound, "", "No such operation.")
	errMethodNotAllowed = problem(http.StatusMethodNotAllowed, typeMethodNotAllowed, "",
		"The path does not take this method; the Allow header lists the methods it takes.")
	errUnauthenticated = problem(http.StatusUnauthorized, typeUnauthenticated, "", "Sign in to continue.")
	errSessionExpired  = problem(http.StatusUnauthorized, typeUnauthenticated, codeSessionExpired,
		"The session expired; sign in again.")
	errInvalidCredentials = problem(http.StatusUnauthorized, typeUnauthenticated, codeInvalidCredentials,
		"The login, the password or the code is wrong.")
	errCSRF = problem(http.StatusForbidden, typeForbidden, codeCSRFInvalid,
		"The X-CSRF-Token header is missing or wrong.")
	errSessionRequired = problem(http.StatusForbidden, typeForbidden, codeSessionRequired,
		"This operation accepts the web session only.")
	errTooLarge = problem(http.StatusRequestEntityTooLarge, typePayloadTooLarge, "",
		"The request body is larger than 1 MiB.")
	errServiceAccountDenied = problem(http.StatusForbidden, typeForbidden, codeServiceAccountDenied,
		"A Service account has no profile; this operation needs a User.")
	errOIDCNotEnabled = problem(http.StatusConflict, typeConflict, codeOIDCNotEnabled, "OIDC sign-in is switched off.")
	errInternal       = problem(http.StatusInternalServerError, typeInternal, "", "The request failed; try again later.")
)

// writeProblem answers p as application/problem+json; instance is the request path.
func writeProblem(w http.ResponseWriter, r *http.Request, p *Problem) {
	body := gen.Problem{
		Type:   problemBase + p.Type,
		Title:  titles[p.Type],
		Status: p.Status,
	}
	if p.Detail != "" {
		body.Detail = &p.Detail
	}
	if p.Code != "" {
		body.Code = &p.Code
	}
	if len(p.Errors) > 0 {
		body.Errors = &p.Errors
	}
	// A path under /api/v1/ical/, in any form, is a misdirected link of an iCal feed, which carries its token, and so
	// is any path with the token's prefix: no instance.
	if instance := r.URL.Path; !strings.HasPrefix(path.Clean(instance), BasePath+schedules.FeedBasePath) &&
		!strings.Contains(instance, tokens.PrefixIcal) {
		body.Instance = &instance
	}
	if p.Type == typeRouteHasOpenGroups {
		count := int(p.OpenAlertGroupCount)
		body.OpenAlertGroupCount = &count
	}
	body.RelatedAlertGroup = p.RelatedAlertGroup
	if len(p.LinkRules) > 0 {
		body.LinkRules = &p.LinkRules
	}
	if len(p.InUseBy) > 0 {
		body.InUseBy = &p.InUseBy
	}
	body.AttemptsRemaining = p.AttemptsRemaining
	body.GatewayClass = p.GatewayClass
	if p.RetryAfter > 0 {
		body.RetryAfterSeconds = &p.RetryAfter
		w.Header().Set(retryAfterHeader, strconv.Itoa(p.RetryAfter))
	}
	w.Header().Set("Content-Type", contentTypeProblem)
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(body)
}

// problemFor maps an error of a handler or a domain package to its problem. An error it does not know is 500
// internal and is logged; the answer never carries the error text.
func (s *Server) problemFor(ctx context.Context, operation string, err error) *Problem {
	if p, ok := errors.AsType[*Problem](err); ok {
		return p
	}
	if t, ok := errors.AsType[*auth.ThrottledError](err); ok {
		p := problem(http.StatusTooManyRequests, typeRateLimited, "",
			"Too many failed sign-ins; wait before the next attempt.")
		p.RetryAfter = t.Seconds()
		return p
	}
	if t, ok := errors.AsType[*tokens.RateLimitedError](err); ok {
		p := problem(http.StatusTooManyRequests, typeRateLimited, "",
			"The token sent too many requests; wait before the next one.")
		p.RetryAfter = t.Seconds()
		return p
	}
	if l, ok := errors.AsType[*delivery.LimitedError](err); ok {
		p := problem(http.StatusServiceUnavailable, typeInteractiveExhausted, "",
			fmt.Sprintf("No rate-limit token was free within %d s.", int(delivery.InteractiveBudget.Seconds())))
		p.RetryAfter = l.Seconds()
		return p
	}
	if right, ok := errors.AsType[messageprofiles.Denied](err); ok {
		return forbidden(right)
	}
	if f, ok := errors.AsType[*messageprofiles.FieldError](err); ok {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		p.Errors[0].Line, p.Errors[0].Column = positive(f.Line), positive(f.Column)
		return p
	}
	if f, ok := errors.AsType[*tokens.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*oidc.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*integrations.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*routing.FieldError](err); ok {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		p.Errors[0].Line, p.Errors[0].Column = positive(f.Line), positive(f.Column)
		return p
	}
	if f, ok := errors.AsType[*links.FieldError](err); ok {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		p.Errors[0].Line, p.Errors[0].Column = positive(f.Line), positive(f.Column)
		return p
	}
	if f, ok := errors.AsType[*connections.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*destinations.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*mentions.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if c, ok := errors.AsType[*destinations.CheckFailedError](err); ok {
		return checkFailedProblem(c)
	}
	if m, ok := errors.AsType[*connections.MessengerError](err); ok {
		return problem(http.StatusConflict, typeConflict, "", cmp.Or(m.Messenger, "Mattermost")+" refused the call: "+
			m.Text)
	}
	if f, ok := errors.AsType[*groups.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if r, ok := errors.AsType[*groups.RefusedError](err); ok {
		p := problem(http.StatusConflict, typeCommandRefused, r.Code, r.Detail())
		if r.Related != nil {
			p.RelatedAlertGroup = &gen.AlertGroupRef{Id: r.Related.PublicID, Number: int(r.Related.Number)}
		}
		return p
	}
	if f, ok := errors.AsType[*groups.ForbiddenError](err); ok {
		return forbidden(f.Permission)
	}
	if o, ok := errors.AsType[*routing.OpenAlertGroupsError](err); ok {
		p := problem(http.StatusConflict, typeRouteHasOpenGroups, "",
			"The Route still has open Alert Groups; move them to the Default route first.")
		p.OpenAlertGroupCount = o.Count
		return p
	}
	if f, ok := errors.AsType[*users.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*organization.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*teams.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*notificationrules.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	if f, ok := errors.AsType[*schedules.FieldError](err); ok {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		if f.Reason != "" {
			reason := gen.NotPageableReason(f.Reason)
			p.Errors[0].Reason = &reason
		}
		return p
	}
	if f, ok := errors.AsType[*escalation.FieldError](err); ok {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		if f.Reason != "" {
			reason := gen.NotPageableReason(f.Reason)
			p.Errors[0].Reason = &reason
		}
		return p
	}
	if f, ok := errors.AsType[*maintenance.FieldError](err); ok {
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		return errInvalidCredentials
	case errors.Is(err, auth.ErrSessionExpired):
		return errSessionExpired
	case errors.Is(err, auth.ErrOIDCSessionEnded):
		return problem(http.StatusUnauthorized, typeUnauthenticated, codeOIDCSessionEnded,
			"The identity provider no longer accepts your account; sign in again.")
	case errors.Is(err, auth.ErrUnauthenticated):
		return errUnauthenticated
	case errors.Is(err, tokens.ErrInvalidToken):
		return problem(http.StatusUnauthorized, typeUnauthenticated, codeInvalidCredentials,
			"The token is missing, wrong, revoked or expired.")
	case errors.Is(err, tokens.ErrOIDCRecheckRequired):
		return problem(http.StatusUnauthorized, typeUnauthenticated, codeOIDCRecheckRequired,
			"Sign in through OIDC to make your tokens work again.")
	case errors.Is(err, tokens.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Service account or token.")
	case errors.Is(err, tokens.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken,
			"Another Service account has this name; names are compared case-insensitively.")
	case errors.Is(err, tokens.ErrVersionMismatch), errors.Is(err, notificationrules.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, notificationrules.ErrUserNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such user.")
	case errors.Is(err, integrations.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Integration or Integration token.")
	case errors.Is(err, integrations.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Integration has this name.")
	case errors.Is(err, integrations.ErrBuiltinImmutable):
		return problem(http.StatusConflict, typeConflict, codeBuiltinImmutable,
			"The built-in Muster Integration cannot be changed, deleted or given a token.")
	case errors.Is(err, integrations.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, teams.ErrOwnsProfiles):
		return problem(http.StatusConflict, typeConflict, codeTeamInUse, "Move or delete this Team's Message profiles first.")
	case errors.Is(err, messageprofiles.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, messageprofiles.ErrBuiltinImmutable):
		return problem(http.StatusConflict, typeConflict, codeBuiltinImmutable, "Copy the built-in Message profile before editing it.")
	case errors.Is(err, messageprofiles.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Message profile has this name.")
	case errors.Is(err, messageprofiles.ErrRuleRead):
		return forbidden(gen.LinkRulesRead)
	case errors.Is(err, organization.ErrProfileImpactRequired):
		return problem(http.StatusConflict, typeConflict, codeProfileImpactRequired, "Analyse and confirm the dependent Message profile changes first.")
	case errors.Is(err, messagetests.ErrClosed):
		return errNotImplemented
	case errors.Is(err, messagetests.ErrSession):
		return problem(http.StatusNotFound, typeNotFound, "", "No such active Editor test session or operation.")
	case errors.Is(err, messagetests.ErrKeyConflict):
		return problem(http.StatusConflict, typeConflict, "message_test_key_conflict", "Use a new operation key for a different request.")
	case errors.Is(err, messagetests.ErrEventMismatch):
		return fieldProblem(http.StatusUnprocessableEntity, "/draft/simulation/event", fieldInvalidFormat, "Select the event of the requested reply slot.")
	case errors.Is(err, messagetests.ErrRootRequired):
		return problem(http.StatusConflict, typeConflict, "message_test_root_required", "Publish a test Root message before sending a reply.")
	case errors.Is(err, messagetests.ErrThreadUnavailable):
		return problem(http.StatusConflict, typeConflict, "message_test_thread_unavailable", "The discussion copy of this test Root message is unavailable.")
	case errors.Is(err, messagetests.ErrSlotConflict):
		return problem(http.StatusConflict, typeConflict, "message_test_slot_conflict", "Read the current slot and operation before continuing.")
	case errors.Is(err, messagetests.ErrConfirmation):
		return problem(http.StatusConflict, typeConflict, "message_test_confirmation_required", "Confirm the current target or the previous attempt before continuing.")
	case errors.Is(err, messagetests.ErrChanged):
		return problem(http.StatusConflict, typeConflict, codeTestTargetChanged, "Check the Destination again before confirming it.")
	case errors.Is(err, messagetests.ErrUnavailable):
		return problem(http.StatusConflict, typeConflict, codeTestTargetUnavailable, "The messenger target could not be verified.")
	case errors.Is(err, messageprofiles.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Message profile.")
	case errors.Is(err, links.ErrTableNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Lookup table.")
	case errors.Is(err, links.ErrRuleNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Link rule.")
	case errors.Is(err, links.ErrTableNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Lookup table has this name.")
	case errors.Is(err, links.ErrRuleNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Link rule has this name.")
	case errors.Is(err, links.ErrInUse):
		return inUseProblem(err)
	case errors.Is(err, links.ErrBuiltinImmutable):
		return problem(http.StatusConflict, typeConflict, codeBuiltinImmutable,
			"The built-in Explore rule cannot be deleted, renamed or given another scope; its Matchers and URL "+
				"template can be edited.")
	case errors.Is(err, links.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, destinations.ErrNotFound):
		return errDestinationNotFound
	case errors.Is(err, destinations.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Destination has this name.")
	case errors.Is(err, destinations.ErrVersionMismatch), errors.Is(err, connections.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, connections.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Connection.")
	case errors.Is(err, connections.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Connection has this name.")
	case errors.Is(err, connections.ErrInUse):
		return problem(http.StatusConflict, typeConflict, codeInUse,
			"Destinations use this Connection; delete them or move them to another Connection first.")
	case errors.Is(err, connections.ErrNotMattermost):
		return problem(http.StatusConflict, typeConflict, "", "This is not a Mattermost Connection.")
	case errors.Is(err, connections.ErrTeamMentionsChanged):
		return problem(http.StatusConflict, typeConflict, codeTeamMentionsChanged,
			"Teams kept adding Team mentions for this Connection while it was being deleted; delete it again.")
	case errors.Is(err, connections.ErrGroupsNotListed):
		return problem(http.StatusConflict, typeConflict, codeGroupsNotListed,
			"This Connection lists no groups: Telegram has no group mentions, a bridge's groups are entered by name, "+
				"and a Slack Connection needs the scope usergroups:read, found by its check.")
	case errors.Is(err, routing.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Route.")
	case errors.Is(err, routing.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken, "Another Route has this name.")
	case errors.Is(err, routing.ErrDefaultImmutable):
		return problem(http.StatusConflict, typeDefaultRoute, "",
			"The Default route is always last: it cannot be deleted or moved.")
	case errors.Is(err, routing.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, routing.ErrSuggestionNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Route suggestion.")
	case errors.Is(err, routing.ErrSuggestionObsolete):
		return problem(http.StatusConflict, typeConflict, codeSuggestionObsolete,
			"The Route suggestion no longer applies: a Route other than the Default route takes its alerts, or it "+
				"needs a Destination.")
	case errors.Is(err, teams.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Team.")
	case errors.Is(err, teams.ErrNotInTeam):
		return problem(http.StatusNotFound, typeNotFound, "", "The User is not in the Team.")
	case errors.Is(err, teams.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken,
			"Another Team has this name; names are compared case-insensitively.")
	case errors.Is(err, teams.ErrSlugTaken):
		return problem(http.StatusConflict, typeConflict, codeSlugTaken, "Another Team has this slug.")
	case errors.Is(err, teams.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, teams.ErrInUse):
		return teamInUseProblem(err)
	case errors.Is(err, schedules.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Schedule.")
	case errors.Is(err, schedules.ErrOverrideNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Override of the Schedule.")
	case errors.Is(err, schedules.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken,
			"Another Schedule of the Team has this name; names are compared case-insensitively.")
	case errors.Is(err, schedules.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, schedules.ErrNotInTeam):
		return problem(http.StatusConflict, typeConflict, codeNotInTeam,
			"Only the people in the Team of the Schedule and Admins make its Overrides.")
	case errors.Is(err, schedules.ErrOverrideEnded):
		return problem(http.StatusConflict, typeConflict, codeOverrideEnded,
			"The Override has ended; it can be neither changed nor deleted.")
	case errors.Is(err, schedules.ErrInUse):
		return scheduleInUseProblem(err)
	case errors.Is(err, escalation.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Escalation chain.")
	case errors.Is(err, escalation.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken,
			"Another Escalation chain has this name; names are compared case-insensitively.")
	case errors.Is(err, escalation.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, escalation.ErrInUse):
		return chainInUseProblem(err)
	case errors.Is(err, maintenance.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Maintenance window.")
	case errors.Is(err, maintenance.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, maintenance.ErrEnded):
		return problem(http.StatusConflict, typeConflict, codeWindowEnded,
			"The Maintenance window has ended; it can be neither changed, closed nor deleted.")
	case errors.Is(err, maintenance.ErrActive):
		return problem(http.StatusConflict, typeConflict, codeWindowActive,
			"The Maintenance window is active: close it instead; an active window is never deleted.")
	case errors.Is(err, maintenance.ErrNotStarted):
		return problem(http.StatusConflict, typeConflict, codeWindowPlanned,
			"The Maintenance window has not started: delete it instead.")
	case errors.Is(err, groups.ErrNotFound), errors.Is(err, delivery.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Alert Group.")
	case errors.Is(err, groups.ErrRouteNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Route.")
	case errors.Is(err, groups.ErrDefaultRoute):
		return problem(http.StatusConflict, typeDefaultRoute, "",
			"The Default route keeps its Alert Groups: there is nothing to move.")
	case errors.Is(err, ingest.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Stored Snapshot, or it is past retention.")
	case errors.Is(err, auth.ErrPasswordTooShort):
		return fieldProblem(http.StatusUnprocessableEntity, "/new_password", fieldTooShort,
			"The password is shorter than "+strconv.Itoa(auth.PasswordMinLength)+" characters.")
	case errors.Is(err, auth.ErrNotLocal):
		return problem(http.StatusConflict, typeConflict, codeLocalUserOnly,
			"The account signs in through OIDC and has no password to change.")
	case errors.Is(err, users.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such user.")
	case errors.Is(err, users.ErrNameTaken):
		return problem(http.StatusConflict, typeConflict, codeNameTaken,
			"Another user has this login; logins are compared case-insensitively.")
	case errors.Is(err, users.ErrLastAdmin):
		return problem(http.StatusConflict, typeConflict, codeLastAdmin,
			"The Organization needs an active Admin: the last one cannot be disabled, deleted or given a lower Role.")
	case errors.Is(err, users.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, users.ErrRoleLocked):
		return problem(http.StatusConflict, typeConflict, codeRoleLocked,
			"The identity provider decides the Role of this account while OIDC and Role sync are on.")
	case errors.Is(err, users.ErrNotLinked):
		return problem(http.StatusConflict, typeConflict, codeOIDCNotLinked,
			"The account does not sign in through OIDC, so there is nothing to convert to local.")
	case errors.Is(err, users.ErrLinkNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such password setup link.")
	case errors.Is(err, users.ErrLinkExpired):
		return problem(http.StatusGone, typeGone, codeLinkExpired,
			"The password setup link expired; ask an Admin for a new one.")
	case errors.Is(err, users.ErrLinkUsed):
		return problem(http.StatusGone, typeGone, codeLinkUsed,
			"The password setup link was used or replaced by a newer one.")
	case errors.Is(err, auth.ErrTOTPNotPending):
		return problem(http.StatusConflict, typeConflict, codeTOTPNotPending, "The session is not waiting for a code.")
	case errors.Is(err, totp.ErrAlreadyEnrolled):
		return problem(http.StatusConflict, typeConflict, codeTOTPAlreadyEnrolled, "TOTP is already on.")
	case errors.Is(err, totp.ErrNotStarted):
		return problem(http.StatusConflict, typeConflict, codeTOTPNotStarted,
			"No TOTP enrolment was begun, or another one replaced it; begin the enrolment again.")
	case errors.Is(err, totp.ErrNotEnrolled):
		return problem(http.StatusConflict, typeConflict, codeTOTPNotEnrolled, "There is no TOTP to use or change.")
	case errors.Is(err, totp.ErrOwnTOTP):
		return problem(http.StatusForbidden, typeForbidden, "",
			"Remove your own TOTP from your profile, with your password or a code.")
	case errors.Is(err, totp.ErrUserNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such user.")
	case errors.Is(err, oidc.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, oidc.ErrNotEnabled):
		return errOIDCNotEnabled
	case errors.Is(err, oidc.ErrAlreadyLinked):
		return problem(http.StatusConflict, typeConflict, codeOIDCAlreadyLinked,
			"The account already signs in through OIDC.")
	case errors.Is(err, oidc.ErrTooManyRequests):
		p := problem(http.StatusTooManyRequests, typeRateLimited, "",
			"Too many OIDC sign-ins are in progress; try again in a minute.")
		p.RetryAfter = 60
		return p
	case errors.Is(err, organization.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.Is(err, live.ErrTooManyStreams):
		p := problem(http.StatusTooManyRequests, typeRateLimited, "",
			"Too many live-updates streams are open; close a tab or try again later.")
		p.RetryAfter = int(live.CheckInterval.Seconds())
		return p
	}
	// A client that went away cancels its request: nothing reaches it, and the request metric still counts the 500.
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return errInternal
	}
	s.log.Log(ctx, logging.APIRequestFailed, logging.F("operation", operation), logging.F("error", err.Error()))
	return errInternal
}

// validationProblem maps the errors of the request validation (kin-openapi) to a 400 validation-failed problem with
// one item per field. A detail says which rule the field breaks and never repeats the value, which may be a password.
func validationProblem(err error) *Problem {
	p := problem(http.StatusBadRequest, typeValidationFailed, "", detailValidationFailed)
	var walk func(error)
	walk = func(err error) {
		re, ok := err.(*openapi3filter.RequestError) //nolint:errorlint // the direct type decides between the cases
		if !ok {
			if multi, isMulti := err.(openapi3.MultiError); isMulti { //nolint:errorlint // as above
				for _, e := range multi {
					walk(e)
				}
				return
			}
			p.Errors = append(p.Errors, item("", fieldInvalidFormat))
			return
		}
		if re.Parameter != nil {
			code := fieldInvalidFormat
			if errors.Is(re.Err, openapi3filter.ErrInvalidRequired) {
				code = fieldRequired
			}
			p.Errors = append(p.Errors, item("/"+re.Parameter.In+"/"+re.Parameter.Name, code))
			return
		}
		p.Errors = append(p.Errors, bodyItems(re.Err)...)
	}
	walk(err)
	if len(p.Errors) == 0 {
		p.Errors = append(p.Errors, item("", fieldInvalidFormat))
	}
	return p
}

// bodyItems are the items of the errors in the request body. kin-openapi reports them in two forms: a SchemaError
// with the failing keyword and the path of the field, from its own validator, and, from the JSON Schema 2020-12
// validator it uses for OpenAPI 3.1, SchemaErrors whose reason reads "at '<pointer>': <message>", wrapped in the
// Origin of the error of the whole body.
func bodyItems(err error) []gen.ProblemError {
	if multi, ok := err.(openapi3.MultiError); ok { //nolint:errorlint // the list of the body's errors
		var out []gen.ProblemError
		for _, e := range multi {
			out = append(out, bodyItems(e)...)
		}
		return out
	}
	se, ok := err.(*openapi3.SchemaError) //nolint:errorlint // a wrapped SchemaError is reached through Origin below
	if !ok {
		if errors.Is(err, openapi3filter.ErrInvalidRequired) {
			return []gen.ProblemError{item("", fieldRequired)}
		}
		return []gen.ProblemError{item("", fieldInvalidFormat)}
	}
	if multi, ok := errors.AsType[openapi3.MultiError](se.Origin); ok {
		return bodyItems(multi)
	}
	if se.SchemaField != "" {
		return []gen.ProblemError{keywordItem(se)}
	}
	return messageItems(se.Reason)
}

// keywordItem is the item of an error of kin-openapi's own validator.
func keywordItem(se *openapi3.SchemaError) gen.ProblemError {
	pointer := pointerOf(se.JSONPointer())
	switch se.SchemaField {
	case "required":
		if name, ok := quoted(se.Reason, `property "`, `"`); ok && !strings.HasSuffix(pointer, "/"+escapePointer(name)) {
			pointer += "/" + escapePointer(name)
		}
		return item(pointer, fieldRequired)
	case "minLength", "minItems":
		return item(pointer, fieldTooShort)
	case "maxLength", "maxItems":
		return item(pointer, fieldTooLong)
	}
	return item(pointer, fieldInvalidFormat)
}

// pointerMessage reads the reason of an error of the JSON Schema 2020-12 validator, `[error at "<pointer>": ]at
// '<pointer>': <message>`: the pointer and the message. The pointer is the first one, before the message, which may
// quote the value.
func pointerMessage(reason string) (pointer, msg string, ok bool) {
	_, rest, ok := strings.Cut(reason, "at '")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, "': ")
}

// messageItems are the items of an error of the JSON Schema validator, read from its message.
func messageItems(reason string) []gen.ProblemError {
	pointer, msg, ok := pointerMessage(reason)
	if !ok {
		return []gen.ProblemError{item("", fieldInvalidFormat)}
	}
	switch {
	case strings.HasPrefix(msg, "missing propert"):
		var out []gen.ProblemError
		for name := range strings.SplitSeq(msg[strings.Index(msg, " ")+1:], ", ") {
			if n, ok := quoted(name, "'", "'"); ok {
				out = append(out, item(pointer+"/"+escapePointer(n), fieldRequired))
			}
		}
		if len(out) > 0 {
			return out
		}
		return []gen.ProblemError{item(pointer, fieldRequired)}
	case strings.HasPrefix(msg, "minLength"), strings.HasPrefix(msg, "minItems"):
		return []gen.ProblemError{item(pointer, fieldTooShort)}
	case strings.HasPrefix(msg, "maxLength"), strings.HasPrefix(msg, "maxItems"):
		return []gen.ProblemError{item(pointer, fieldTooLong)}
	}
	return []gen.ProblemError{item(pointer, fieldInvalidFormat)}
}

// quoted returns the text of s after the first opening and before the next closing.
func quoted(s, opening, closing string) (string, bool) {
	_, rest, ok := strings.Cut(s, opening)
	if !ok {
		return "", false
	}
	name, _, ok := strings.Cut(rest, closing)
	return name, ok && name != ""
}

func pointerOf(path []string) string {
	var b strings.Builder
	for _, p := range path {
		b.WriteString("/" + escapePointer(p))
	}
	return b.String()
}

func escapePointer(token string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(token)
}

// fieldDetails explain the codes of the validation items; they never repeat the value.
var fieldDetails = map[string]string{
	fieldRequired:      "The field is missing.",
	fieldInvalidFormat: "The value does not have the expected type, format or one of the allowed values.",
	fieldTooShort:      "The value is too short.",
	fieldTooLong:       "The value is too long.",
}

func item(pointer, code string) gen.ProblemError {
	detail := fieldDetails[code]
	return gen.ProblemError{Pointer: pointer, Code: code, Detail: &detail}
}
