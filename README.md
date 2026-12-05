# enum Go API Client

Go client for the [enum](https://enum.co) API.

## Install

```bash
go get github.com/enumco/client-go
```

## Usage

```go
package main

import (
 "context"
 "fmt"
 "log"

 client "github.com/enumco/client-go"
 apiv1 "github.com/enumco/proto-gen-go/gen/enum/api/v1"
)

func main() {
 c, err := client.New(client.WithToken("your-api-token"))
 if err != nil {
  log.Fatal(err)
 }
 defer c.Close()

 resp, err := c.Organizations.ListOrganizations(context.Background(), &apiv1.ListOrganizationsRequest{})
 if err != nil {
  log.Fatal(err)
 }

 for _, org := range resp.GetOrganizations() {
  fmt.Println(org.GetName())
 }
}
```

## Services

| Field | Service |
|---|---|
| `c.Organizations` | OrganizationService |
| `c.Projects` | ProjectService |
| `c.Regions` | RegionService |
| `c.AvailabilityZones` | AvailabilityZoneService |
| `c.Users` | UserService |
| `c.Kubernetes.Clusters` | KubernetesClusterService |
| `c.Storage.Users` | ObjectStorageUserService |
| `c.Storage.AccessKeys` | ObjectStorageAccessKeyService |
| `c.Storage.Buckets` | ObjectStorageBucketService |
| `c.Storage.Policies` | ObjectStorageUserPolicyService |
| `c.DNS.Zones` | DnsZoneService |
| `c.DNS.RecordSets` | DnsRecordSetService |
| `c.ServiceAccounts` | ServiceAccountService |
| `c.ApiKeys` | ApiKeyService |
| `c.Operations` | OperationService |

## Operations

Every create, update, delete and verify returns an Operation. The change goes on after the response.

```go
resp, err := c.Storage.Buckets.CreateObjectStorageBucket(ctx, req)
if err != nil {
 log.Fatal(err)
}

op, err := client.WaitOperation(ctx, c.Operations, resp.GetOperation())
if err != nil {
 log.Fatal(err)
}

if err := client.OperationErr(op); err != nil {
 reason, _ := client.Reason(err)
 log.Fatal(reason)
}
```

| Function | Description |
|---|---|
| `WaitOperation(ctx, c, op)` | Waits until the Operation has ended or `ctx` ends. Waits out `RATE_LIMITED`, `UNAVAILABLE` and an API it cannot reach, and gets the Operation instead on `TOO_MANY_WAITS` |
| `Ended(op)` | Whether the Operation succeeded, failed or was cancelled |
| `OperationErr(op)` | An `*OperationError` for a failed or cancelled Operation, else `nil` |
| `Reason(err)` | The reason of a failed request or Operation, and its values |
| `RetryAfterOpenOperation(ctx, c, send)` | Calls `send` again after an open Operation that blocked it has ended |

Every request that takes a `request_id` gets a new one when you set none. To retry a request safely, set `request_id` yourself and send the same ID again.

## Options

| Option | Description |
|---|---|
| `WithToken(token string)` | Bearer token for authentication |
| `WithAddr(addr string)` | Override the API endpoint (default: `api.enum.co:443`) |
| `WithTLS(creds credentials.TransportCredentials)` | Custom TLS configuration |
| `WithInsecure()` | Disable TLS - for local development only |

The client uses TLS with system roots by default. No extra configuration needed for production use.

## Documentation

See [enum Docs](https://docs.enum.co/api/).

## License

[Apache License 2.0](LICENSE)
