// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package files

// Secret name constants — each constant value equals the vault secret name it represents.
const (
	// Auth tokens
	SecretTokenPrivateKey = "tokenPrivateKey"
	SecretTokenPublicKey  = "tokenPublicKey"

	// Codesphere core
	SecretDomainAuthPrivateKey = "domainAuthPrivateKey"
	SecretDomainAuthPublicKey  = "domainAuthPublicKey"
	SecretCustomCertificateKey = "customCertificateKey"

	// OIDC
	SecretOidcClientID     = "oidcClientId"
	SecretOidcClientSecret = "oidcClientSecret"

	// GitHub
	SecretGithubAppsClientID     = "githubAppsClientId"
	SecretGithubAppsClientSecret = "githubAppsClientSecret"

	// GitLab
	SecretGitlabAppClientID     = "gitlabAppClientId"
	SecretGitlabAppClientSecret = "gitlabAppClientSecret"

	// Bitbucket
	SecretBitbucketAppsClientID     = "bitbucketAppsClientId"
	SecretBitbucketAppsClientSecret = "bitbucketAppsClientSecret"

	// Azure DevOps
	SecretAzureDevOpsAppClientID     = "azureDevOpsAppClientId"
	SecretAzureDevOpsAppClientSecret = "azureDevOpsAppClientSecret"

	// Registry
	SecretRegistryUsername = "registryUsername"
	SecretRegistryPassword = "registryPassword"

	// ACME
	SecretAcmeEabMacKey              = "acmeEabMacKey"
	SecretAcmeCustomDomainsEabMacKey = "acmeCustomDomainsEabMacKey"

	// OpenBao
	SecretOpenBaoPassword = "openBaoPassword"

	// OpenFGA
	SecretOpenFgaPresharedKey            = "openFgaPresharedKey"
	SecretOpenfgaDbBackupAccessKeyID     = "openfgaDbBackupAccessKeyId"
	SecretOpenfgaDbBackupSecretAccessKey = "openfgaDbBackupSecretAccessKey"

	// Monitoring
	SecretLokiGatewayBasicAuthPassword = "lokiGatewayBasicAuthPassword"
	SecretCentralOtelCreds             = "centralOtelCreds"

	// Postgres
	SecretPostgresCaKeyPem            = "postgresCaKeyPem"
	SecretPostgresPassword            = "postgresPassword"
	SecretPostgresPrimaryServerKeyPem = "postgresPrimaryServerKeyPem"
	SecretPostgresReplicaPassword     = "postgresReplicaPassword"
	SecretPostgresReplicaServerKeyPem = "postgresReplicaServerKeyPem"

	// Ceph
	SecretCephSSHPrivateKey = "cephSshPrivateKey"
	SecretRgwAdminAccessKey = "rgwAdminAccessKey"
	SecretRgwAdminSecretKey = "rgwAdminSecretKey"

	// SSH workspace proxy
	SecretSSHWorkspaceProxyHostKey = "sshWorkspaceProxyHostKey"

	// Cluster / TLS
	SecretSelfSignedCaKeyPem = "selfSignedCaKeyPem"

	// Mounter
	SecretMounterHmacSecret = "mounterHmacSecret"

	// Workspace proxy
	SecretWorkspaceProxyGrantReceiptSecret = "workspaceProxyGrantReceiptSecret"

	// Nix
	SecretPrivNixSigningKey = "privNixSigningKey"
	SecretPubNixSigningKey  = "pubNixSigningKey"

	// Generated-only (not consumed by merge)
	SecretManagedServiceSecrets = "managedServiceSecrets"
	SecretKubeConfig            = "kubeConfig"

	// Default/optional
	SecretDigitalOceanAPIToken          = "digitalOceanApiToken"
	SecretMongoDbPasswordEncryptionKey  = "mongoDbPasswordEncryptionKey"
	SecretGoogleCloudAvatarPrivateKey   = "googleCloudAvatarPrivateKey"
	SecretGoogleCloudVMImagesPrivateKey = "googleCloudVmImagesPrivateKey"
	SecretGoogleClientID                = "googleClientId"
	SecretGoogleClientSecret            = "googleClientSecret"
	SecretGoogleCloudAvatarBucket       = "googleCloudAvatarBucket"
	SecretGoogleCloudAvatarClientEmail  = "googleCloudAvatarClientEmail"
	SecretGoogleCloudAvatarProjectID    = "googleCloudAvatarProjectId"
	SecretGitHubClientID                = "gitHubClientId"
	SecretGitHubClientSecret            = "gitHubClientSecret"
	SecretGitlabClientID                = "gitlabClientId"
	SecretGitlabClientSecret            = "gitlabClientSecret"
	SecretBitbucketClientID             = "bitbucketClientId"
	SecretBitbucketClientSecret         = "bitbucketClientSecret"
	SecretRecaptchaKey                  = "recaptchaKey"
	SecretRecaptchaSecret               = "recaptchaSecret"
	SecretRecaptchaKeyV3                = "recaptchaKeyV3"
	SecretRecaptchaSecretV3             = "recaptchaSecretV3"
	SecretRecaptchaClientEmailV3        = "recaptchaClientEmailV3"
	SecretRecaptchaProjectIDV3          = "recaptchaProjectIdV3"
	SecretStripeWebhookEndpointSecret   = "stripeWebhookEndpointSecret"
	SecretStripePublishableKey          = "stripePublishableKey"
	SecretStripeSecretKey               = "stripeSecretKey"
	SecretSendGridAPIKey                = "sendGridApiKey"
)

// PostgresUserSecretName returns the vault secret name holding the postgres username of the
// service with the given name, e.g. "auth" -> "postgresUserAuth".
func PostgresUserSecretName(serviceName string) string {
	return "postgresUser" + Capitalize(serviceName)
}

// PostgresPasswordSecretName returns the vault secret name holding the postgres password of the
// service with the given name, e.g. "auth" -> "postgresPasswordAuth".
func PostgresPasswordSecretName(serviceName string) string {
	return "postgresPassword" + Capitalize(serviceName)
}

// AdditionalRegistryUsernameSecret names the vault entry holding the username of the additional
// registry with the given name.
func AdditionalRegistryUsernameSecret(name string) string {
	return name + "RegistryUsername"
}

// AdditionalRegistryPasswordSecret names the vault entry holding the password of the additional
// registry with the given name.
func AdditionalRegistryPasswordSecret(name string) string {
	return name + "RegistryPassword"
}
