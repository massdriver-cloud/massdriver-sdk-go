// Package deployments provides operations for Massdriver deployments — the
// records of infrastructure provisioning operations against [instance]s.
//
// Each deployment carries a single [Action] (PROVISION, DECOMMISSION, or
// PLAN), the bundle version that ran, the snapshotted params, and the
// lifecycle [Status]. Deployments are immutable once created — modifications
// happen by creating new deployments.
//
// The package surfaces several flavors of deployment creation:
//
//   - [Service.Create] — start a deployment immediately. The standard path.
//   - [Service.Propose] — create a deployment in PROPOSED status that requires
//     approval before running. Use for change-management workflows where
//     an operator must review params before they apply.
//   - [Service.Approve] / [Service.Reject] — release or discard a proposal.
//     [Service.Abort] cancels any pending/approved/running deployment.
//   - [Service.Plan] — re-run an existing deployment's params as a dry-run
//     preview, without mutating anything.
//   - [Service.Rollback] — propose a return to a past deployment's exact state.
//
// [Service.Compare] diffs two deployments' snapshotted configuration.
//
// Logs are accessed separately via [Service.GetLogs] to keep the standard
// [Service.Get]/[Service.Iter] payloads small.
//
// Construct a [*Service] with [New] passing the low-level client, or use the
// pre-wired [massdriver.Client.Deployments] field on the top-level SDK client.
package deployments

import (
	"context"
	"fmt"
	"iter"
	"strings"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/scalars"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/client"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/decode"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/gen"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/paging"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

// Service is the receiver for deployment operations. Construct with [New];
// for the typical case you'll use the [massdriver.Client.Deployments] field.
type Service struct {
	client *client.Client
}

// New returns a [*Service] bound to the given low-level client.
//
// Most callers should use [massdriver.New] instead, which constructs the
// low-level client and pre-wires every service. Use [New] only when you
// need a single service in isolation or for tests with a custom client.
func New(c *client.Client) *Service { return &Service{client: c} }

// Deployment is a Massdriver deployment record — alias of [types.Deployment].
type Deployment = types.Deployment

// Status is a deployment's lifecycle state.
type Status string

const (
	StatusProposed  Status = "PROPOSED"
	StatusRejected  Status = "REJECTED"
	StatusApproved  Status = "APPROVED"
	StatusPending   Status = "PENDING"
	StatusRunning   Status = "RUNNING"
	StatusCompleted Status = "COMPLETED"
	StatusFailed    Status = "FAILED"
	StatusAborted   Status = "ABORTED"
)

// IsTerminal reports whether the supplied status string is one of the
// terminal deployment states (COMPLETED, FAILED, REJECTED, ABORTED). A
// deployment in a terminal state cannot transition again.
//
// Accepts a string so it works directly on Deployment.Status without a cast:
//
//	if deployments.IsTerminal(dep.Status) { ... }
func IsTerminal(status string) bool {
	switch Status(status) {
	case StatusCompleted, StatusFailed, StatusRejected, StatusAborted:
		return true
	case StatusProposed, StatusApproved, StatusPending, StatusRunning:
		return false
	}
	return false
}

// Action is the infrastructure operation a deployment performs.
type Action string

const (
	// ActionProvision creates or updates infrastructure.
	ActionProvision Action = "PROVISION"
	// ActionDecommission tears down all infrastructure managed by the instance.
	ActionDecommission Action = "DECOMMISSION"
	// ActionPlan generates a dry-run preview without applying changes.
	// Not valid for [Propose]; use [Create] for plans.
	ActionPlan Action = "PLAN"
)

// SortField is the field a [Service.Iter] result can be ordered by.
type SortField string

const (
	// SortByUpdatedAt — most recently active first. Default when no sort given.
	SortByUpdatedAt SortField = "UPDATED_AT"
	SortByCreatedAt SortField = "CREATED_AT"
	SortByStatus    SortField = "STATUS"
)

// SortOrder is the direction of a sort.
type SortOrder string

const (
	SortAsc  SortOrder = "ASC"
	SortDesc SortOrder = "DESC"
)

// ListInput controls a [Service.Iter] call. Zero value lists every deployment
// the caller can see, sorted by most recently active first.
type ListInput struct {
	// InstanceID limits results to one instance.
	InstanceID string
	// Status limits results to deployments in that lifecycle state.
	Status Status
	// Action limits results to that infrastructure operation type.
	Action Action
	// OciRepoName limits to deployments of bundles from that repo.
	OciRepoName string
	// BundleID limits to deployments stamped with a specific bundle version
	// (`name@version`) or release channel (`name@~1`, `name@latest`).
	BundleID string

	SortBy    SortField
	SortOrder SortOrder

	PageSize int
	// After is the opaque cursor from a prior [types.Page].Next, selecting
	// which page to start from. Empty starts at the first page. For Iter it
	// sets the starting page; for ListPage it selects the single page returned.
	After string
}

// CreateInput is the input for [Service.Create]. Params are validated server-side
// against the bundle's params schema and snapshotted onto the deployment.
type CreateInput struct {
	// Action is the operation to perform: PROVISION, DECOMMISSION, or PLAN.
	Action Action
	// Params are the bundle configuration values to apply. The server
	// requires a full, schema-valid param set for every action — including
	// DECOMMISSION — and has no "reuse saved params" mode; to redeploy an
	// instance's current configuration, read it via Instances.Get and pass
	// its Params back here. Nil is sent as an empty object, which fails
	// validation unless the bundle has no required params.
	Params map[string]any
	// Message is an optional commit-message-like description.
	Message string
	// Version runs this bundle version (a pinned tag, a release channel such
	// as ~1.2, or either with +dev) without setting it on the instance. Empty
	// runs the instance's version. To change the version the instance deploys
	// from now on, set it with Instances.Update and leave this empty.
	Version string
}

// ProposeInput is the input for [Service.Propose]. Same shape as [CreateInput]
// without Version, and Action is restricted to PROVISION or DECOMMISSION (PLAN
// is not proposable).
type ProposeInput struct {
	// Action must be ActionProvision or ActionDecommission.
	Action Action
	// Params are the bundle configuration values that will apply if the
	// proposal is approved.
	Params map[string]any
	// Message is an optional description. Functions as the proposal's
	// rationale for reviewers.
	Message string
}

// Get retrieves a deployment by ID. Includes the parent instance with slim
// environment/bundle/component refs. Logs are not included; call [Service.GetLogs].
//
// Returns [gql.ErrNotFound] (wrapped, match with [errors.Is]) when no deployment
// with the given ID exists in the configured organization.
func (s *Service) Get(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.GetDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("get deployment %s: %w", id, err))
	}
	if resp.Deployment.Id == "" {
		return nil, fmt.Errorf("get deployment %s: %w", id, gql.ErrNotFound)
	}
	return toDeployment(resp.Deployment)
}

// GetLogs returns the deployment's logs to-date as a single concatenated
// string, oldest-first. Each batch is appended in order; if a batch's
// message doesn't end in a newline a separator is inserted so adjacent
// batches don't fuse onto one line.
//
// For live tailing — receiving new batches as they arrive — use
// [Service.StreamLogs] instead. A common pattern is to call GetLogs first
// to print the backfill, then open a stream for whatever the deployment
// emits next.
func (s *Service) GetLogs(ctx context.Context, id string) (string, error) {
	resp, err := gen.GetDeploymentLogs(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return "", gql.ClassifyError(fmt.Errorf("get logs for deployment %s: %w", id, err))
	}
	var sb strings.Builder
	for _, l := range resp.Deployment.Logs {
		sb.WriteString(l.Message)
		if !strings.HasSuffix(l.Message, "\n") {
			sb.WriteByte('\n')
		}
	}
	return sb.String(), nil
}

// Iter returns a lazy [iter.Seq2] over deployments matching input, fetching
// pages on demand. It is the recommended way to list: ranging the sequence
// streams results without buffering the whole match set, and breaking out of
// the loop stops requesting further pages. The yielded error is non-nil exactly
// once, on a failed page fetch, after which iteration stops.
//
// Returned [Deployment]s carry a slim instance ref (id+name only) and no
// params/logs — call [Service.Get] / [Service.GetLogs] for those. To buffer
// every match into a slice, wrap with [types.Collect].
func (s *Service) Iter(ctx context.Context, input ListInput) iter.Seq2[Deployment, error] {
	return paging.Iter(ctx, input.After, s.page(input))
}

// ListPage returns a single page of deployments matching input. input.PageSize
// bounds the page and input.After (an opaque cursor from a prior page's Next)
// selects which page. Use it for stateless pagination — e.g. a UI or CLI that
// hands the returned [types.Page].Next back to its own client to fetch the next
// page on demand.
func (s *Service) ListPage(ctx context.Context, input ListInput) (types.Page[Deployment], error) {
	return s.page(input)(ctx, input.After)
}

// page builds the single-page fetcher shared by Iter and ListPage.
func (s *Service) page(input ListInput) paging.FetchFunc[Deployment] {
	filter := buildListFilter(input)
	sort := buildListSort(input)
	limit := input.PageSize
	return func(ctx context.Context, after string) (types.Page[Deployment], error) {
		resp, err := gen.ListDeployments(ctx, s.client.GQLv2, s.client.Config.OrganizationID, filter, sort, scalars.NewCursor(limit, after))
		if err != nil {
			return types.Page[Deployment]{}, gql.ClassifyError(fmt.Errorf("list deployments: %w", err))
		}
		items := make([]Deployment, 0, len(resp.Deployments.Items))
		for _, item := range resp.Deployments.Items {
			d, derr := toDeployment(item)
			if derr != nil {
				return types.Page[Deployment]{}, derr
			}
			items = append(items, *d)
		}
		return types.Page[Deployment]{
			Items:    items,
			Next:     resp.Deployments.Cursor.Next,
			Previous: resp.Deployments.Cursor.Previous,
		}, nil
	}
}

// Create starts a new deployment for the named instance. The deployment
// enters the lifecycle at PENDING and transitions to RUNNING when execution
// begins.
func (s *Service) Create(ctx context.Context, instanceID string, input CreateInput) (*Deployment, error) {
	resp, err := gen.CreateDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, instanceID, gen.CreateDeploymentInput{
		Action:  gen.DeploymentAction(input.Action),
		Params:  emptyIfNil(input.Params),
		Message: input.Message,
		Version: input.Version,
	})
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("create deployment for instance %s: %w", instanceID, err))
	}
	if err := gql.CheckMutation("create deployment", resp.CreateDeployment.Successful, resp.CreateDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.CreateDeployment.Result)
}

// Propose creates a deployment in PROPOSED status that requires approval
// before running. Approve with [Service.Approve], reject with [Service.Reject].
//
// PLAN is not a valid action here — plans are non-destructive previews and
// don't need an approval gate. Server returns a validation error if you
// pass ActionPlan.
func (s *Service) Propose(ctx context.Context, instanceID string, input ProposeInput) (*Deployment, error) {
	resp, err := gen.ProposeDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, instanceID, gen.ProposeDeploymentInput{
		Action:  gen.ProposeDeploymentAction(input.Action),
		Params:  emptyIfNil(input.Params),
		Message: input.Message,
	})
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("propose deployment for instance %s: %w", instanceID, err))
	}
	if err := gql.CheckMutation("propose deployment", resp.ProposeDeployment.Successful, resp.ProposeDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.ProposeDeployment.Result)
}

// emptyIfNil substitutes an empty map for nil params. The wire type is
// non-null (Map!), so nil would serialize as JSON null and fail GraphQL
// type validation with an opaque error; an empty object reaches the
// bundle's params schema instead, which produces a real validation message.
func emptyIfNil(params map[string]any) map[string]any {
	if params == nil {
		return map[string]any{}
	}
	return params
}

// Approve releases a PROPOSED deployment into the run queue. The deployment
// transitions to APPROVED and runs as soon as nothing else is running on the
// instance. Only valid for deployments currently in PROPOSED status. When the
// instance's environment has separation of duty enabled, the proposer's own
// approval is rejected — a second reviewer must approve (the proposer can
// still withdraw with [Service.Reject]).
func (s *Service) Approve(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.ApproveDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("approve deployment %s: %w", id, err))
	}
	if err := gql.CheckMutation("approve deployment", resp.ApproveDeployment.Successful, resp.ApproveDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.ApproveDeployment.Result)
}

// Reject discards a PROPOSED deployment permanently. Transition to REJECTED
// is terminal — rejected deployments never run. Only valid for deployments
// currently in PROPOSED status.
func (s *Service) Reject(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.RejectDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("reject deployment %s: %w", id, err))
	}
	if err := gql.CheckMutation("reject deployment", resp.RejectDeployment.Successful, resp.RejectDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.RejectDeployment.Result)
}

// Plan runs a fresh PLAN against an existing deployment's params. The source
// deployment's params are copied onto a new deployment with action PLAN,
// which runs as a dry-run preview — nothing on the source deployment, the
// instance's saved configuration, or any other deployment is mutated.
//
// The source can be in any status: use it to preview a proposal before
// approving, replay a completed deployment, or scope out a rollback against
// an older snapshot. The returned deployment is the new PLAN, not the source.
func (s *Service) Plan(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.PlanDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("plan deployment %s: %w", id, err))
	}
	if err := gql.CheckMutation("plan deployment", resp.PlanDeployment.Successful, resp.PlanDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.PlanDeployment.Result)
}

// Rollback proposes a return to a past deployment's exact state. It takes the
// source deployment — the historical run to return to, which must be a
// COMPLETED PROVISION — and creates a new PROPOSED PROVISION deployment that
// snapshots the source's params, connection wiring, bundle version, and
// release.
//
// The returned proposal goes through the normal review flow: approve with
// [Service.Approve], discard with [Service.Reject], or preview with
// [Service.Plan]. On approval the instance is pinned to the source
// deployment's exact bundle version, params, and connection snapshot —
// overriding whatever release is currently configured.
func (s *Service) Rollback(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.RollbackDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("rollback deployment %s: %w", id, err))
	}
	if err := gql.CheckMutation("rollback deployment", resp.RollbackDeployment.Successful, resp.RollbackDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.RollbackDeployment.Result)
}

// Abort cancels a PENDING, APPROVED, or RUNNING deployment. The deployment
// transitions to ABORTED. Note: a running deployment aborted mid-flight
// leaves any partial infrastructure changes the provisioner had applied in
// place. Use [Service.Reject] to discard a PROPOSED deployment.
func (s *Service) Abort(ctx context.Context, id string) (*Deployment, error) {
	resp, err := gen.AbortDeployment(ctx, s.client.GQLv2, s.client.Config.OrganizationID, id)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("abort deployment %s: %w", id, err))
	}
	if err := gql.CheckMutation("abort deployment", resp.AbortDeployment.Successful, resp.AbortDeployment.Messages); err != nil {
		return nil, err
	}
	return toDeployment(resp.AbortDeployment.Result)
}

func toDeployment(v any) (*Deployment, error) {
	d := Deployment{}
	if err := decode.Decode(v, &d); err != nil {
		return nil, fmt.Errorf("decode deployment: %w", err)
	}
	return &d, nil
}

func buildListFilter(input ListInput) *gen.DeploymentsFilter {
	filter := &gen.DeploymentsFilter{}
	set := false
	if input.InstanceID != "" {
		filter.InstanceId = &gen.IdFilter{Eq: input.InstanceID}
		set = true
	}
	if input.Status != "" {
		filter.Status = &gen.DeploymentStatusFilter{Eq: gen.DeploymentStatus(input.Status)}
		set = true
	}
	if input.Action != "" {
		filter.Action = &gen.DeploymentActionFilter{Eq: gen.DeploymentAction(input.Action)}
		set = true
	}
	if input.OciRepoName != "" {
		filter.OciRepoName = &gen.OciRepoNameFilter{Eq: input.OciRepoName}
		set = true
	}
	if input.BundleID != "" {
		filter.BundleId = &gen.BundleIdFilter{Eq: input.BundleID}
		set = true
	}
	if !set {
		return nil
	}
	return filter
}

func buildListSort(input ListInput) *gen.DeploymentsSort {
	if input.SortBy == "" && input.SortOrder == "" {
		return nil
	}
	field := gen.DeploymentsSortFieldUpdatedAt
	switch input.SortBy {
	case SortByCreatedAt:
		field = gen.DeploymentsSortFieldCreatedAt
	case SortByStatus:
		field = gen.DeploymentsSortFieldStatus
	case SortByUpdatedAt:
		// already the default
	}
	order := gen.SortOrderDesc
	if input.SortOrder == SortAsc {
		order = gen.SortOrderAsc
	}
	return &gen.DeploymentsSort{Field: field, Order: order}
}
