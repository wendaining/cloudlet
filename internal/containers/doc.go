// Package containers manages Docker Engine container lifecycles for platform
// execution units. It prepares images from immutable digest references, creates
// containers with deterministic names and ownership labels, starts and observes
// them, reads the published loopback port, and probes HTTP readiness through
// that endpoint within a bounded deadline. It stops or removes only containers
// that belong to the requested environment, project, resource and execution
// generation. Platform-prepared regular files are copied as read-only files
// before startup. Their archive digest is recorded with the container so the
// execution service rejects adoption with different code or configuration.
//
// AccessPublished publishes the container port on the host loopback interface
// for local development. AccessNetwork joins the project's platform-managed
// bridge network and exposes the container port only to peers on that network.
// The adapter observes the actual published loopback port or the internal
// network endpoint, including a stable DNS alias for network peers.
//
// EnsureNetwork creates or returns the bridge network of one project and
// records its environment, project, component and resource ownership labels.
// FindNetwork and RemoveNetwork only accept the canonical project network with
// matching labels; RemoveNetwork refuses a network that still has attached
// containers. Create and Start reject unmanaged networks and networks owned by
// another project, so a container cannot join a different project's network.
// Project networks are scoped to the environment and project rather than to a
// single execution.
//
// Logs reads a bounded standard output and standard error snapshot after
// verifying the container name and ownership labels. Docker's multiplexed log
// format preserves the stdout and stderr identity, and the returned payload
// never exceeds the requested byte and time range limits.
//
// ListManaged lists every managed container of one environment, including
// stopped containers, and ObserveManaged observes one of them by Docker ID
// after checking only the managed and environment labels. The pair supports
// reporting containers whose project or resource metadata is missing without
// weakening the ownership checks used for lifecycle operations.
//
// WatchEvents subscribes to the lifecycle events of the managed containers of
// one environment. The stream is filtered by the managed and environment
// labels, so another instance's containers never reach the caller. Callers
// close the subscription with EventStream.Close, resubscribe after the stream
// ends, and reconcile the registered executions to cover events missed while
// the connection was down.
//
// ProbeHostLimits reads Docker Engine information and reports the host support
// scope for the CPU, memory, PIDs and open-file limits applied by the adapter.
// Acceptance tests use bounded workloads to verify the actual trigger and
// cleanup results.
package containers
