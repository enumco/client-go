package client

import (
	"crypto/tls"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	apiv1 "github.com/enumco/proto-gen-go/gen/enum/api/v1"
)

const defaultAddr = "api.enum.co:443"

type KubernetesClient struct {
	Clusters apiv1.KubernetesClusterServiceClient
}

type ObjectStorageClient struct {
	Users      apiv1.ObjectStorageUserServiceClient
	AccessKeys apiv1.ObjectStorageAccessKeyServiceClient
	Buckets    apiv1.ObjectStorageBucketServiceClient
	Policies   apiv1.ObjectStorageUserPolicyServiceClient
}

type DNSClient struct {
	Zones      apiv1.DnsZoneServiceClient
	RecordSets apiv1.DnsRecordSetServiceClient
}

type Client struct {
	Organizations     apiv1.OrganizationServiceClient
	Projects          apiv1.ProjectServiceClient
	Regions           apiv1.RegionServiceClient
	AvailabilityZones apiv1.AvailabilityZoneServiceClient
	Users             apiv1.UserServiceClient
	Registration      apiv1.RegistrationServiceClient
	Kubernetes        KubernetesClient
	Storage           ObjectStorageClient
	DNS               DNSClient
	ServiceAccounts   apiv1.ServiceAccountServiceClient
	ApiKeys           apiv1.ApiKeyServiceClient
	Operations        apiv1.OperationServiceClient

	conn *grpc.ClientConn
}

// c, err := client.New(client.WithToken("..."))
func New(opts ...ClientOption) (*Client, error) {
	o := &options{addr: defaultAddr}
	for _, opt := range opts {
		opt(o)
	}

	if o.creds == nil {
		o.creds = credentials.NewTLS(&tls.Config{})
	}

	dialOpts := append(slices.Clone(o.dialOpts), grpc.WithTransportCredentials(o.creds), grpc.WithChainUnaryInterceptor(requestIDInterceptor))

	conn, err := grpc.NewClient(o.addr, dialOpts...)
	if err != nil {
		return nil, err
	}

	return &Client{
		Organizations:     apiv1.NewOrganizationServiceClient(conn),
		Projects:          apiv1.NewProjectServiceClient(conn),
		Regions:           apiv1.NewRegionServiceClient(conn),
		AvailabilityZones: apiv1.NewAvailabilityZoneServiceClient(conn),
		Users:             apiv1.NewUserServiceClient(conn),
		Registration:      apiv1.NewRegistrationServiceClient(conn),
		Kubernetes: KubernetesClient{
			Clusters: apiv1.NewKubernetesClusterServiceClient(conn),
		},
		Storage: ObjectStorageClient{
			Users:      apiv1.NewObjectStorageUserServiceClient(conn),
			AccessKeys: apiv1.NewObjectStorageAccessKeyServiceClient(conn),
			Buckets:    apiv1.NewObjectStorageBucketServiceClient(conn),
			Policies:   apiv1.NewObjectStorageUserPolicyServiceClient(conn),
		},
		DNS: DNSClient{
			Zones:      apiv1.NewDnsZoneServiceClient(conn),
			RecordSets: apiv1.NewDnsRecordSetServiceClient(conn),
		},
		ServiceAccounts: apiv1.NewServiceAccountServiceClient(conn),
		ApiKeys:         apiv1.NewApiKeyServiceClient(conn),
		Operations:      apiv1.NewOperationServiceClient(conn),
		conn:            conn,
	}, nil
}

func (c *Client) Close() error {
	return c.conn.Close()
}
