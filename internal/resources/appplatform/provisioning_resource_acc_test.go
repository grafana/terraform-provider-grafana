package appplatform_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/grafana/authlib/claims"
	sdkresource "github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform"
	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	terraformresource "github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const (
	provisioningConnectionResourceName = "grafana_apps_provisioning_connection_v0alpha1.test"
	provisioningRepositoryResourceName = "grafana_apps_provisioning_repository_v0alpha1.test"
	provisioningLocalRepositoryPath    = "conf/provisioning"
)

// A user creates a GitHub App connection, then edits only descriptive fields like
// title/description. The connection should stay usable and keep pointing at the
// same secure material because no secret rotation was requested.
func TestAccProvisioningConnection_basic(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-conn-" + strings.ToLower(acctest.RandString(8))
	keyV1 := provisioningFixturePath(t, "github-app-private-key-v1.pem")
	titleV1 := "Acceptance GitHub App connection"
	titleV2 := "Acceptance GitHub App connection updated"
	descriptionV1 := "Acceptance test connection"
	descriptionV2 := "Acceptance test connection updated"
	var privateKeyNameV1 string
	var tokenNameV1 string

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningConnectionDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningConnectionConfig(uid, titleV1, descriptionV1, keyV1, 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "metadata.uid", uid),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.title", titleV1),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.description", descriptionV1),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.type", "github"),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.github.app_id", "12345"),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "secure_version", "1"),
					testAccProvisioningConnectionEventually(provisioningConnectionResourceName, func(conn *appplatform.ProvisioningConnection) error {
						if conn.Secure.PrivateKey.Name == "" {
							return fmt.Errorf("expected private key secure reference to be populated")
						}
						if conn.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						privateKeyNameV1 = conn.Secure.PrivateKey.Name
						tokenNameV1 = conn.Secure.Token.Name
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningConnectionConfig(uid, titleV2, descriptionV2, keyV1, 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.title", titleV2),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "spec.description", descriptionV2),
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "secure_version", "1"),
					testAccProvisioningConnectionEventually(provisioningConnectionResourceName, func(conn *appplatform.ProvisioningConnection) error {
						if privateKeyNameV1 == "" || tokenNameV1 == "" {
							return fmt.Errorf("missing baseline secure references from initial apply")
						}
						if conn.Secure.PrivateKey.Name == "" {
							return fmt.Errorf("expected private key secure reference to remain populated after spec update")
						}
						if conn.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to remain populated after spec update")
						}
						if conn.Secure.PrivateKey.Name != privateKeyNameV1 {
							return fmt.Errorf("expected private key secure reference to remain unchanged after spec update, got %q", conn.Secure.PrivateKey.Name)
						}
						if conn.Secure.Token.Name != tokenNameV1 {
							return fmt.Errorf("expected token secure reference to remain unchanged after spec update, got %q", conn.Secure.Token.Name)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      provisioningConnectionResourceName,
				ImportState:       true,
				ImportStateVerify: true,
				// Grafana's GitHub connection mutator rewrites spec.url to the installation URL
				// on read, so import returns a canonicalized value rather than the configured base URL.
				ImportStateVerifyIgnore: []string{
					"metadata.version",
					"options.%",
					"options.overwrite",
					"secure",
					"secure_version",
					"spec.url",
				},
				ImportStateIdFunc: importStateUIDFunc(provisioningConnectionResourceName),
			},
		},
	})
}

// A user rotates the private key on an existing GitHub App connection and bumps
// secure_version to tell Terraform to resend secure inputs. Grafana should accept
// the new key and rotate the derived secure references for the connection.
func TestAccProvisioningConnection_secureRotation(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-conn-rotate-" + strings.ToLower(acctest.RandString(8))
	keyV1 := provisioningFixturePath(t, "github-app-private-key-v1.pem")
	keyV2 := provisioningFixturePath(t, "github-app-private-key-v2.pem")

	var privateKeyNameV1 string
	var tokenNameV1 string

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningConnectionDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningConnectionConfig(uid, "Acceptance GitHub App connection", "Acceptance test connection", keyV1, 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "secure_version", "1"),
					testAccProvisioningConnectionEventually(provisioningConnectionResourceName, func(conn *appplatform.ProvisioningConnection) error {
						if conn.Secure.PrivateKey.Name == "" {
							return fmt.Errorf("expected private key secure reference to be populated")
						}
						if conn.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						privateKeyNameV1 = conn.Secure.PrivateKey.Name
						tokenNameV1 = conn.Secure.Token.Name
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningConnectionConfig(uid, "Acceptance GitHub App connection", "Acceptance test connection", keyV2, 2),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningConnectionResourceName, "secure_version", "2"),
					testAccProvisioningConnectionEventually(provisioningConnectionResourceName, func(conn *appplatform.ProvisioningConnection) error {
						if privateKeyNameV1 == "" || tokenNameV1 == "" {
							return fmt.Errorf("missing baseline secure references from initial apply")
						}
						if conn.Secure.PrivateKey.Name == "" {
							return fmt.Errorf("expected rotated private key secure reference to be populated")
						}
						if conn.Secure.Token.Name == "" {
							return fmt.Errorf("expected rotated token secure reference to be populated")
						}
						if conn.Secure.PrivateKey.Name == privateKeyNameV1 {
							return fmt.Errorf("expected private key secure reference to rotate, still %q", conn.Secure.PrivateKey.Name)
						}
						if conn.Secure.Token.Name == tokenNameV1 {
							return fmt.Errorf("expected token secure reference to rotate, still %q", conn.Secure.Token.Name)
						}
						return nil
					}),
				),
			},
		},
	})
}

// A user creates a Git Sync repository with inline token/webhook secrets, then
// later edits ordinary fields like title, description, or path. The repository
// should update in place without rotating any of the existing secure references.
func TestAccProvisioningRepository_basic(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-basic-" + strings.ToLower(acctest.RandString(8))
	token := acctest.RandString(24)
	webhookSecret := acctest.RandString(24)
	titleV1 := "Acceptance Git Sync repository"
	titleV2 := "Acceptance Git Sync repository updated"
	descriptionV1 := "Acceptance test repository"
	descriptionV2 := "Acceptance test repository updated"
	pathV1 := "examples"
	pathV2 := "docs"
	webhookBaseURLV1 := "https://hooks-v1.example.com"
	webhookBaseURLV2 := "https://hooks-v2.example.com"
	var tokenNameV1 string
	var webhookSecretNameV1 string

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryConfig(uid, titleV1, descriptionV1, pathV1, token, webhookSecret, webhookBaseURLV1, 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "metadata.uid", uid),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.title", titleV1),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.description", descriptionV1),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.type", "github"),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.github.branch", "main"),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.github.path", pathV1),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.webhook.base_url", webhookBaseURLV1),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected webhook secret secure reference to be populated")
						}
						if repo.Spec.Webhook == nil {
							return fmt.Errorf("expected webhook configuration to be populated")
						}
						if repo.Spec.Webhook.BaseURL != webhookBaseURLV1 {
							return fmt.Errorf("expected webhook base URL %q, got %q", webhookBaseURLV1, repo.Spec.Webhook.BaseURL)
						}
						tokenNameV1 = repo.Secure.Token.Name
						webhookSecretNameV1 = repo.Secure.WebhookSecret.Name
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningRepositoryConfig(uid, titleV2, descriptionV2, pathV2, token, webhookSecret, webhookBaseURLV2, 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.title", titleV2),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.description", descriptionV2),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.github.path", pathV2),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.webhook.base_url", webhookBaseURLV2),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if tokenNameV1 == "" || webhookSecretNameV1 == "" {
							return fmt.Errorf("missing baseline secure references from initial apply")
						}
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to remain populated after spec update")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected webhook secret secure reference to remain populated after spec update")
						}
						if repo.Secure.Token.Name != tokenNameV1 {
							return fmt.Errorf("expected token secure reference to remain unchanged after spec update, got %q", repo.Secure.Token.Name)
						}
						if repo.Secure.WebhookSecret.Name != webhookSecretNameV1 {
							return fmt.Errorf("expected webhook secret secure reference to remain unchanged after spec update, got %q", repo.Secure.WebhookSecret.Name)
						}
						if repo.Spec.Webhook == nil {
							return fmt.Errorf("expected webhook configuration to remain populated after spec update")
						}
						if repo.Spec.Webhook.BaseURL != webhookBaseURLV2 {
							return fmt.Errorf("expected updated webhook base URL %q, got %q", webhookBaseURLV2, repo.Spec.Webhook.BaseURL)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      provisioningRepositoryResourceName,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"metadata.version",
					"options.%",
					"options.overwrite",
					"secure",
					"secure_version",
				},
				ImportStateIdFunc: importStateUIDFunc(provisioningRepositoryResourceName),
			},
		},
	})
}

// A user rotates the repository token and webhook secret and bumps secure_version
// on purpose. Terraform should resend the secure values and Grafana should store
// fresh secure references for both secrets.
func TestAccProvisioningRepository_secureRotation(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-rotate-" + strings.ToLower(acctest.RandString(8))
	tokenV1 := acctest.RandString(24)
	tokenV2 := acctest.RandString(24)
	webhookSecretV1 := acctest.RandString(24)
	webhookSecretV2 := acctest.RandString(24)

	var tokenNameV1 string
	var webhookSecretNameV1 string

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", tokenV1, webhookSecretV1, "", 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected webhook secret secure reference to be populated")
						}
						tokenNameV1 = repo.Secure.Token.Name
						webhookSecretNameV1 = repo.Secure.WebhookSecret.Name
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", tokenV2, webhookSecretV2, "", 2),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "2"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if tokenNameV1 == "" || webhookSecretNameV1 == "" {
							return fmt.Errorf("missing baseline secure references from initial apply")
						}
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected rotated token secure reference to be populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected rotated webhook secret secure reference to be populated")
						}
						if repo.Secure.Token.Name == tokenNameV1 {
							return fmt.Errorf("expected token secure reference to rotate, still %q", repo.Secure.Token.Name)
						}
						if repo.Secure.WebhookSecret.Name == webhookSecretNameV1 {
							return fmt.Errorf("expected webhook secret secure reference to rotate, still %q", repo.Secure.WebhookSecret.Name)
						}
						return nil
					}),
				),
			},
		},
	})
}

// A user changes the secure inputs in configuration but forgets to bump
// secure_version. From their point of view this should be a no-op: Terraform
// should not resend the changed secrets, so the repository should keep pointing
// at the same stored secure references.
func TestAccProvisioningRepository_secureChangeIgnoredWithoutVersionChange(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-same-version-" + strings.ToLower(acctest.RandString(8))
	tokenV1 := acctest.RandString(24)
	tokenV2 := acctest.RandString(24)
	webhookSecretV1 := acctest.RandString(24)
	webhookSecretV2 := acctest.RandString(24)

	var tokenNameV1 string
	var webhookSecretNameV1 string

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", tokenV1, webhookSecretV1, "", 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected baseline token secure reference to be populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected baseline webhook secret secure reference to be populated")
						}
						tokenNameV1 = repo.Secure.Token.Name
						webhookSecretNameV1 = repo.Secure.WebhookSecret.Name
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", tokenV2, webhookSecretV2, "", 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if tokenNameV1 == "" || webhookSecretNameV1 == "" {
							return fmt.Errorf("missing baseline secure references from initial apply")
						}
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to remain populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected webhook secret secure reference to remain populated")
						}
						if repo.Secure.Token.Name != tokenNameV1 {
							return fmt.Errorf("expected token secure reference to remain unchanged without secure_version bump, got %q", repo.Secure.Token.Name)
						}
						if repo.Secure.WebhookSecret.Name != webhookSecretNameV1 {
							return fmt.Errorf("expected webhook secret secure reference to remain unchanged without secure_version bump, got %q", repo.Secure.WebhookSecret.Name)
						}
						return nil
					}),
				),
			},
		},
	})
}

// A user removes only the webhook secret from an existing repository while keeping
// the token and bumping secure_version. Grafana should delete the webhook secret
// reference but keep the repository otherwise valid and still authenticated.
func TestAccProvisioningRepository_secureRemoval(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-remove-" + strings.ToLower(acctest.RandString(8))
	token := acctest.RandString(24)
	webhookSecret := acctest.RandString(24)

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", token, webhookSecret, "", 1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "1"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						if repo.Secure.WebhookSecret.Name == "" {
							return fmt.Errorf("expected webhook secret secure reference to be populated")
						}
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningRepositoryConfig(uid, "Acceptance Git Sync repository", "Acceptance test repository", "examples", token, "", "", 2),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "secure_version", "2"),
					testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
						// secure_version bumps intentionally re-apply configured secure values, so
						// the surviving token reference may rotate even though only webhook_secret
						// was removed in config.
						if repo.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to remain populated")
						}
						if repo.Secure.WebhookSecret.Name != "" {
							return fmt.Errorf("expected webhook secret secure reference to be removed, got %q", repo.Secure.WebhookSecret.Name)
						}
						return nil
					}),
				),
			},
		},
	})
}

// A user references secure values by name from the spec instead of using the
// deprecated secure block. Changing a name sends the new reference. Dropping a name
// removes only that reference and keeps the others.
func TestAccProvisioningRepository_secureValueReferences(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-refs-" + strings.ToLower(acctest.RandString(8))
	suffix := strings.ToLower(acctest.RandString(6))
	tokenA := "pat-a-" + suffix
	tokenB := "pat-b-" + suffix
	signingKey := "signing-key-" + suffix

	expectNames := func(token, signing string) terraformresource.TestCheckFunc {
		return testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
			if repo.Secure.Token.Name != token {
				return fmt.Errorf("expected token reference %q, got %q", token, repo.Secure.Token.Name)
			}
			if repo.Secure.CommitSigningKey.Name != signing {
				return fmt.Errorf("expected signing key reference %q, got %q", signing, repo.Secure.CommitSigningKey.Name)
			}
			return nil
		})
	}

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryConfigWithRefs(uid, tokenA, ""),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckNoResourceAttr(provisioningRepositoryResourceName, "secure_version"),
					expectNames(tokenA, ""),
				),
			},
			{
				Config: testAccProvisioningRepositoryConfigWithRefs(uid, tokenB, signingKey),
				Check:  expectNames(tokenB, signingKey),
			},
			{
				Config: testAccProvisioningRepositoryConfigWithRefs(uid, tokenB, ""),
				Check:  expectNames(tokenB, ""),
			},
		},
	})
}

// A user moves a repository from a token that a secure value holds to a GitHub App
// connection, and back. Dropping the token reference must remove the token, and
// adding it must replace whatever the connection set. The fixture key is not a real
// GitHub App, so Grafana cannot create a token from the connection here. The test
// checks the references that the provider sends, not a created token.
func TestAccProvisioningRepository_switchBetweenTokenReferenceAndConnection(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	connectionUID := "git-sync-conn-switch-" + strings.ToLower(acctest.RandString(8))
	repositoryUID := "git-sync-repo-switch-" + strings.ToLower(acctest.RandString(8))
	tokenName := "pat-" + strings.ToLower(acctest.RandString(8))
	key := provisioningFixturePath(t, "github-app-private-key-v1.pem")

	usesToken := func() terraformresource.TestCheckFunc {
		return testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
			if repo.Secure.Token.Name != tokenName {
				return fmt.Errorf("expected token reference %q, got %q", tokenName, repo.Secure.Token.Name)
			}
			if repo.Spec.Connection != nil {
				return fmt.Errorf("expected no connection, got %q", repo.Spec.Connection.Name)
			}
			return nil
		})
	}

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningConnectionAndRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositorySwitchConfig(repositoryUID, connectionUID, key, tokenName, false),
				Check:  usesToken(),
			},
			{
				Config: testAccProvisioningRepositorySwitchConfig(repositoryUID, connectionUID, key, tokenName, true),
				Check: testAccProvisioningRepositoryEventually(provisioningRepositoryResourceName, func(repo *appplatform.ProvisioningRepository) error {
					if repo.Secure.Token.Name == tokenName {
						return fmt.Errorf("expected the token reference %q to be removed", tokenName)
					}
					if repo.Spec.Connection == nil || repo.Spec.Connection.Name != connectionUID {
						return fmt.Errorf("expected connection %q, got %+v", connectionUID, repo.Spec.Connection)
					}
					return nil
				}),
			},
			{
				Config: testAccProvisioningRepositorySwitchConfig(repositoryUID, connectionUID, key, tokenName, false),
				Check:  usesToken(),
			},
		},
	})
}

// The connection resource stays in every step, so only the repository changes.
func testAccProvisioningRepositorySwitchConfig(repositoryUID, connectionUID, privateKeyPath, tokenName string, useConnection bool) string {
	auth := fmt.Sprintf("token_secure_name = %q", tokenName)
	if useConnection {
		auth = fmt.Sprintf(`connection {
      name = %q
    }`, connectionUID)
	}

	return fmt.Sprintf(`
%s
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  depends_on = [grafana_apps_provisioning_connection_v0alpha1.github_app]

  metadata {
    uid = %q
  }

  spec {
    title     = "Repository that switches authentication"
    type      = "github"
    workflows = ["branch"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    github {
      url                         = "https://github.com/grafana/terraform-provider-grafana"
      branch                      = "main"
      path                        = "docs"
      generate_dashboard_previews = false
    }

    %s
  }
}
`, testAccProvisioningConnectionResource("github_app", connectionUID, "Switch GitHub App connection", "", privateKeyPath, 1), repositoryUID, auth)
}

func testAccProvisioningRepositoryConfigWithRefs(uid, tokenRef, signingKeyRef string) string {
	commitBlock := ""
	if signingKeyRef != "" {
		commitBlock = fmt.Sprintf(`

    commit {
      signing_method           = "ssh"
      signing_key_secure_name = %q
    }`, signingKeyRef)
	}

	return fmt.Sprintf(`
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  metadata {
    uid = %q
  }

  spec {
    title              = "Acceptance Git Sync repository"
    type               = "github"
    workflows          = ["write"]
    token_secure_name = %q

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    github {
      url                         = "https://github.com/grafana/terraform-provider-grafana"
      branch                      = "main"
      path                        = "examples"
      generate_dashboard_previews = false
    }%s
  }
}
`, uid, tokenRef, commitBlock)
}

// A user configures one reusable GitHub App connection and points a repository at
// it instead of embedding credentials on the repository itself. Removing the
// repository should not remove the shared connection, and the repository should
// disappear cleanly before the referenced connection is torn down.
func TestAccProvisioningRepository_viaConnection(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	connectionUID := "git-sync-conn-ref-" + strings.ToLower(acctest.RandString(8))
	repositoryUID := "git-sync-repo-via-conn-" + strings.ToLower(acctest.RandString(8))
	keyV1 := provisioningFixturePath(t, "github-app-private-key-v1.pem")

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningConnectionAndRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryViaConnectionConfig(connectionUID, repositoryUID, keyV1),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr("grafana_apps_provisioning_connection_v0alpha1.github_app", "metadata.uid", connectionUID),
					terraformresource.TestCheckResourceAttr("grafana_apps_provisioning_repository_v0alpha1.test", "metadata.uid", repositoryUID),
					terraformresource.TestCheckResourceAttr("grafana_apps_provisioning_repository_v0alpha1.test", "spec.connection.name", connectionUID),
					terraformresource.TestCheckResourceAttr("grafana_apps_provisioning_repository_v0alpha1.test", "spec.type", "github"),
					terraformresource.TestCheckResourceAttr("grafana_apps_provisioning_repository_v0alpha1.test", "spec.github.path", "docs"),
					testAccProvisioningConnectionEventually("grafana_apps_provisioning_connection_v0alpha1.github_app", func(conn *appplatform.ProvisioningConnection) error {
						if conn.Secure.PrivateKey.Name == "" {
							return fmt.Errorf("expected private key secure reference to be populated")
						}
						if conn.Secure.Token.Name == "" {
							return fmt.Errorf("expected token secure reference to be populated")
						}
						return nil
					}),
				),
			},
			{
				Config: testAccProvisioningReferencedConnectionConfig(connectionUID, keyV1),
				Check: terraformresource.ComposeTestCheckFunc(
					testAccProvisioningConnectionEventually("grafana_apps_provisioning_connection_v0alpha1.github_app", nil),
					testAccProvisioningRepositoryAbsent(repositoryUID),
				),
			},
		},
	})
}

// A user points Git Sync at a repository already present on disk inside the
// Grafana container. The provider should accept the local path and import it back
// the same way as the other repository modes.
func TestAccProvisioningRepository_local(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-repo-local-" + strings.ToLower(acctest.RandString(8))

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryLocalConfig(uid),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "metadata.uid", uid),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.type", "local"),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.local.path", provisioningLocalRepositoryPath),
				),
			},
			{
				ResourceName:      provisioningRepositoryResourceName,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"metadata.version",
					"options.%",
					"options.overwrite",
				},
				ImportStateIdFunc: importStateUIDFunc(provisioningRepositoryResourceName),
			},
		},
	})
}

// A user manages GitSync repositories across multiple organizations from a single
// provider configuration by setting metadata.org_id per resource. This exercises the
// full lifecycle in a non-default org: create/read in the org's namespace, org_id
// round-tripping through state, and scoped "<orgID>:<uid>" import.
func TestAccProvisioningRepository_multiOrg(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	orgName := "gitsync-multiorg-" + strings.ToLower(acctest.RandString(8))
	uid := "git-sync-repo-org-" + strings.ToLower(acctest.RandString(8))

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProvisioningRepositoryOrgScopedDestroy,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccProvisioningRepositoryMultiOrgConfig(orgName, uid),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "metadata.uid", uid),
					// org_id is resolved from the created organization and preserved in state.
					terraformresource.TestCheckResourceAttrPair(
						provisioningRepositoryResourceName, "metadata.org_id",
						"grafana_organization.test", "org_id",
					),
					terraformresource.TestCheckResourceAttr(provisioningRepositoryResourceName, "spec.type", "local"),
					// The repository must actually live in the target org's namespace, not org 1.
					testAccCheckProvisioningRepositoryInConfiguredOrg(provisioningRepositoryResourceName),
				),
			},
			{
				ResourceName:      provisioningRepositoryResourceName,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"metadata.version",
					"options.%",
					"options.overwrite",
				},
				// Import using the "<orgID>:<uid>" form so the resource is read from the right org.
				ImportStateIdFunc: importStateOrgScopedUIDFunc(provisioningRepositoryResourceName),
			},
		},
	})
}

// A user tries to set secure values on a repository but forgets to set
// secure_version. The provider should reject that configuration up front with a
// clear validation error instead of silently ignoring the secure block.
func TestAccProvisioningRepository_missingSecureVersion(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	waitForProvisioningAPI(t)

	uid := "git-sync-missing-secure-version-" + strings.ToLower(acctest.RandString(8))

	terraformresource.Test(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []terraformresource.TestStep{
			{
				Config:      testAccProvisioningRepositoryMissingSecureVersionConfig(uid),
				ExpectError: regexp.MustCompile("Missing secure version"),
			},
		},
	})
}

func testAccProvisioningRepositoryConfig(uid, title, description, path, token, webhookSecret, webhookBaseURL string, secureVersion int) string {
	secureBlock := fmt.Sprintf(`
  secure {
    token = {
      create = %q
    }`, token)
	if webhookSecret != "" {
		secureBlock += fmt.Sprintf(`
    webhook_secret = {
      create = %q
    }`, webhookSecret)
	}
	secureBlock += `
  }`

	webhookBlock := ""
	if webhookBaseURL != "" {
		webhookBlock = fmt.Sprintf(`

    webhook {
      base_url = %q
    }`, webhookBaseURL)
	}

	return fmt.Sprintf(`
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  metadata {
    uid = "%s"
  }

  spec {
    title       = "%s"
    description = "%s"
    type        = "github"
    workflows   = ["write"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    github {
      url                         = "https://github.com/grafana/terraform-provider-grafana"
      branch                      = "main"
      path                        = "%s"
      generate_dashboard_previews = false
    }%s
  }

%s

  secure_version = %d
}
`, uid, title, description, path, webhookBlock, secureBlock, secureVersion)
}

func testAccProvisioningRepositoryViaConnectionConfig(connectionUID, repositoryUID, privateKeyPath string) string {
	return fmt.Sprintf(`
%s
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  depends_on = [grafana_apps_provisioning_connection_v0alpha1.github_app]

  metadata {
    uid = "%s"
  }

  spec {
    title       = "Repository via connection"
    description = "Repository referencing a connection resource"
    type        = "github"
    workflows   = ["branch"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    github {
      url                         = "https://github.com/grafana/terraform-provider-grafana"
      branch                      = "main"
      path                        = "docs"
      generate_dashboard_previews = false
    }

    connection {
      name = "%s"
    }
  }
}
`, testAccProvisioningConnectionResource("github_app", connectionUID, "Referenced GitHub App connection", "", privateKeyPath, 1), repositoryUID, connectionUID)
}

func testAccProvisioningReferencedConnectionConfig(connectionUID, privateKeyPath string) string {
	return testAccProvisioningConnectionResource("github_app", connectionUID, "Referenced GitHub App connection", "", privateKeyPath, 1)
}

func testAccProvisioningConnectionConfig(uid, title, description, privateKeyPath string, secureVersion int) string {
	return testAccProvisioningConnectionResource("test", uid, title, description, privateKeyPath, secureVersion)
}

func testAccProvisioningConnectionResource(resourceName, uid, title, description, privateKeyPath string, secureVersion int) string {
	descriptionBlock := ""
	if description != "" {
		descriptionBlock = fmt.Sprintf("\n    description = %q", description)
	}

	return fmt.Sprintf(`
resource "grafana_apps_provisioning_connection_v0alpha1" "%s" {
  metadata {
    uid = %q
  }

  spec {
    title = %q%s
    type  = "github"
    url   = "https://github.com"

    github {
      app_id          = "12345"
      installation_id = "67890"
    }
  }

  secure {
    private_key = {
      create = filebase64(%q)
    }
  }

  secure_version = %d
}
`, resourceName, uid, title, descriptionBlock, privateKeyPath, secureVersion)
}

func testAccProvisioningRepositoryLocalConfig(uid string) string {
	return fmt.Sprintf(`
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  metadata {
    uid = "%s"
  }

  spec {
    title       = "Local repository"
    description = "Local repository fixture mounted via Docker Compose"
    type        = "local"
    workflows   = ["write"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    local {
      path = "%s"
    }
  }
}
`, uid, provisioningLocalRepositoryPath)
}

func testAccProvisioningRepositoryMultiOrgConfig(orgName, uid string) string {
	return fmt.Sprintf(`
resource "grafana_organization" "test" {
  name = "%s"
}

resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  metadata {
    uid    = "%s"
    org_id = grafana_organization.test.org_id
  }

  spec {
    title       = "Multi-org local repository"
    description = "Local repository provisioned in a non-default organization"
    type        = "local"
    workflows   = ["write"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    local {
      path = "%s"
    }
  }
}
`, orgName, uid, provisioningLocalRepositoryPath)
}

// orgScopedStateID reads metadata.org_id and metadata.uid for a resource from state.
func orgScopedStateID(s *terraform.State, resourceName string) (int64, string, error) {
	uid, err := stateResourceAttribute(s, resourceName, "metadata.uid")
	if err != nil {
		return 0, "", err
	}
	orgIDStr, err := stateResourceAttribute(s, resourceName, "metadata.org_id")
	if err != nil {
		return 0, "", err
	}
	orgID, err := strconv.ParseInt(orgIDStr, 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("invalid metadata.org_id %q for %s: %w", orgIDStr, resourceName, err)
	}
	return orgID, uid, nil
}

// importStateOrgScopedUIDFunc builds an "<orgID>:<uid>" import ID from state.
func importStateOrgScopedUIDFunc(resourceName string) terraformresource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		orgID, uid, err := orgScopedStateID(s, resourceName)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d:%s", orgID, uid), nil
	}
}

// testAccCheckProvisioningRepositoryInConfiguredOrg verifies the repository exists in the
// organization named by its metadata.org_id, confirming the override actually changed the
// target namespace (rather than writing to the provider-default org).
func testAccCheckProvisioningRepositoryInConfiguredOrg(resourceName string) terraformresource.TestCheckFunc {
	return func(s *terraform.State) error {
		orgID, uid, err := orgScopedStateID(s, resourceName)
		if err != nil {
			return err
		}
		client := testutils.Provider.Meta().(*common.Client)
		if _, err := getProvisioningRepositoryInOrg(context.Background(), client, orgID, uid); err != nil {
			return fmt.Errorf("expected repository %q to exist in org %d: %w", uid, orgID, err)
		}
		return nil
	}
}

// testAccCheckProvisioningRepositoryOrgScopedDestroy confirms the repository is gone from its
// org's namespace after destroy. It reuses waitForProvisioningDestroy, which only treats a
// NotFound response as deleted (any other error is retried, then fails), so a 401/403 or a
// transient 5xx cannot make the test pass incorrectly.
func testAccCheckProvisioningRepositoryOrgScopedDestroy(s *terraform.State) error {
	client := testutils.Provider.Meta().(*common.Client)

	for _, r := range s.RootModule().Resources {
		if r.Type != "grafana_apps_provisioning_repository_v0alpha1" {
			continue
		}

		uid := r.Primary.Attributes["metadata.uid"]
		if uid == "" {
			continue
		}

		orgID, err := strconv.ParseInt(r.Primary.Attributes["metadata.org_id"], 10, 64)
		if err != nil || orgID <= 0 {
			continue
		}

		// Bind the resource's org into a provider-default-shaped getter so the shared
		// NotFound-only destroy check reads from the correct namespace.
		getter := func(ctx context.Context, c *common.Client, name string) (*appplatform.ProvisioningRepository, error) {
			return getProvisioningRepositoryInOrg(ctx, c, orgID, name)
		}
		if err := waitForProvisioningDestroy(context.Background(), client, uid, "repository", getter); err != nil {
			return err
		}
	}

	return nil
}

// getProvisioningRepositoryInOrg reads a repository from a specific organization's namespace.
func getProvisioningRepositoryInOrg(ctx context.Context, client *common.Client, orgID int64, uid string) (*appplatform.ProvisioningRepository, error) {
	rcli, err := client.GrafanaAppPlatformAPI.ClientFor(appplatform.RepositoryKind())
	if err != nil {
		return nil, fmt.Errorf("failed to create provisioning client: %w", err)
	}

	namespacedClient := sdkresource.NewNamespaced(
		sdkresource.NewTypedClient[*appplatform.ProvisioningRepository, *appplatform.ProvisioningRepositoryList](rcli, appplatform.RepositoryKind()),
		claims.OrgNamespaceFormatter(orgID),
	)

	return namespacedClient.Get(ctx, uid)
}

func testAccProvisioningRepositoryMissingSecureVersionConfig(uid string) string {
	return fmt.Sprintf(`
resource "grafana_apps_provisioning_repository_v0alpha1" "test" {
  metadata {
    uid = "%s"
  }

  spec {
    title       = "Missing secure version"
    description = "Acceptance test validation"
    type        = "github"
    workflows   = ["write"]

    sync {
      enabled          = false
      target           = "instance"
      interval_seconds = 300
    }

    github {
      url    = "https://github.com/grafana/terraform-provider-grafana"
      branch = "main"
      path   = "examples"
    }
  }

  secure {
    token = {
      create = "replace-me"
    }
  }
}
`, uid)
}

type provisioningGetter[T any] func(context.Context, *common.Client, string) (T, error)

// Provisioning live API checks poll because Grafana can mutate these resources
// asynchronously after apply (for example canonicalizing GitHub connection URLs
// and generating connection tokens from private keys).
func testAccEventually[T any](resourceName string, getter provisioningGetter[T], check func(T) error) terraformresource.TestCheckFunc {
	return func(s *terraform.State) error {
		uid, err := stateResourceAttribute(s, resourceName, "metadata.uid")
		if err != nil {
			return err
		}

		client := testutils.Provider.Meta().(*common.Client)
		deadline := time.Now().Add(30 * time.Second)
		var lastErr error

		for time.Now().Before(deadline) {
			resource, err := getter(context.Background(), client, uid)
			if err != nil {
				lastErr = err
			} else if check == nil {
				return nil
			} else if err := check(resource); err == nil {
				return nil
			} else {
				lastErr = err
			}

			time.Sleep(1 * time.Second)
		}

		if lastErr == nil {
			lastErr = fmt.Errorf("timed out waiting for %s", resourceName)
		}

		return lastErr
	}
}

func testAccProvisioningConnectionEventually(resourceName string, check func(*appplatform.ProvisioningConnection) error) terraformresource.TestCheckFunc {
	return testAccEventually(resourceName, getProvisioningConnection, check)
}

// Repository live API checks use the same polling pattern as connections because
// provisioning writes can be followed by asynchronous server-side mutations or
// transient read errors while the resource settles.
func testAccProvisioningRepositoryEventually(resourceName string, check func(*appplatform.ProvisioningRepository) error) terraformresource.TestCheckFunc {
	return testAccEventually(resourceName, getProvisioningRepository, check)
}

func testAccProvisioningRepositoryAbsent(uid string) terraformresource.TestCheckFunc {
	return func(_ *terraform.State) error {
		client := testutils.Provider.Meta().(*common.Client)
		return waitForProvisioningDestroy(context.Background(), client, uid, "repository", getProvisioningRepository)
	}
}

func testAccCheckProvisioningConnectionDestroy(s *terraform.State) error {
	return testAccCheckProvisioningDestroy(
		s,
		"grafana_apps_provisioning_connection_v0alpha1",
		"connection",
		getProvisioningConnection,
	)
}

func testAccCheckProvisioningConnectionAndRepositoryDestroy(s *terraform.State) error {
	if err := testAccCheckProvisioningRepositoryDestroy(s); err != nil {
		return err
	}

	return testAccCheckProvisioningConnectionDestroy(s)
}

func testAccCheckProvisioningRepositoryDestroy(s *terraform.State) error {
	return testAccCheckProvisioningDestroy(
		s,
		"grafana_apps_provisioning_repository_v0alpha1",
		"repository",
		getProvisioningRepository,
	)
}

func testAccCheckProvisioningDestroy[T any](
	s *terraform.State,
	resourceType string,
	resourceLabel string,
	getter provisioningGetter[T],
) error {
	client := testutils.Provider.Meta().(*common.Client)

	for _, r := range s.RootModule().Resources {
		if r.Type != resourceType {
			continue
		}

		uid := r.Primary.Attributes["metadata.uid"]
		if uid == "" {
			continue
		}

		if err := waitForProvisioningDestroy(context.Background(), client, uid, resourceLabel, getter); err != nil {
			return err
		}
	}

	return nil
}

func waitForProvisioningDestroy[T any](
	ctx context.Context,
	client *common.Client,
	uid string,
	resourceLabel string,
	getter provisioningGetter[T],
) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error

	for time.Now().Before(deadline) {
		if _, err := getter(ctx, client, uid); err == nil {
			lastErr = fmt.Errorf("provisioning %s %s still exists", resourceLabel, uid)
			time.Sleep(1 * time.Second)
			continue
		} else if apierrors.IsNotFound(err) {
			return nil
		} else {
			lastErr = fmt.Errorf("error checking provisioning %s %s: %w", resourceLabel, uid, err)
			time.Sleep(1 * time.Second)
		}
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("timed out waiting for provisioning %s %s to be deleted", resourceLabel, uid)
	}

	return lastErr
}

func getProvisioningConnection(ctx context.Context, client *common.Client, uid string) (*appplatform.ProvisioningConnection, error) {
	return getProvisioningResource[*appplatform.ProvisioningConnection, *appplatform.ProvisioningConnectionList](
		ctx,
		client,
		uid,
		appplatform.ConnectionKind(),
	)
}

func getProvisioningRepository(ctx context.Context, client *common.Client, uid string) (*appplatform.ProvisioningRepository, error) {
	return getProvisioningResource[*appplatform.ProvisioningRepository, *appplatform.ProvisioningRepositoryList](
		ctx,
		client,
		uid,
		appplatform.RepositoryKind(),
	)
}

func getProvisioningResource[T sdkresource.Object, L sdkresource.ListObject](
	ctx context.Context,
	client *common.Client,
	uid string,
	kind sdkresource.Kind,
) (T, error) {
	var zero T

	rcli, err := client.GrafanaAppPlatformAPI.ClientFor(kind)
	if err != nil {
		return zero, fmt.Errorf("failed to create provisioning client: %w", err)
	}

	ns := claims.OrgNamespaceFormatter(client.GrafanaOrgID)
	namespacedClient := sdkresource.NewNamespaced(
		sdkresource.NewTypedClient[T, L](rcli, kind),
		ns,
	)

	return namespacedClient.Get(ctx, uid)
}

func importStateUIDFunc(resourceName string) terraformresource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		return stateResourceAttribute(s, resourceName, "metadata.uid")
	}
}

func waitForProvisioningAPI(t *testing.T) {
	t.Helper()

	baseURL := strings.TrimRight(os.Getenv("GRAFANA_URL"), "/")
	if baseURL == "" {
		t.Fatal("GRAFANA_URL must be set")
	}

	reqURL := baseURL + "/apis/provisioning.grafana.app/v0alpha1/namespaces/" + claims.OrgNamespaceFormatter(grafanaOrgID(t)) + "/repositories"
	transport, err := testutils.GrafanaTLSTransport()
	if err != nil {
		t.Fatalf("failed to build provisioning readiness HTTP transport: %v", err)
	}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	deadline := time.Now().Add(2 * time.Minute)
	start := time.Now()
	nextLog := 10 * time.Second
	lastResult := "no response yet"

	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, reqURL, nil) //nolint:gosec // URL is from test config
		if err != nil {
			t.Fatalf("failed to create provisioning readiness request: %v", err)
		}

		setGrafanaAuth(req)

		resp, err := client.Do(req) //nolint:gosec // request URL is from test config
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastResult = fmt.Sprintf("status %d", resp.StatusCode)
		} else {
			lastResult = err.Error()
		}

		if elapsed := time.Since(start); elapsed >= nextLog {
			t.Logf("waiting for provisioning API at %s (%s elapsed, last result: %s)", reqURL, elapsed.Round(time.Second), lastResult)
			nextLog += 10 * time.Second
		}

		time.Sleep(2 * time.Second)
	}

	t.Fatalf("timed out waiting for provisioning API at %s (last result: %s)", reqURL, lastResult)
}

func grafanaOrgID(t *testing.T) int64 {
	t.Helper()

	orgIDStr := strings.TrimSpace(os.Getenv("GRAFANA_ORG_ID"))
	if orgIDStr == "" {
		return 1
	}

	orgID, err := strconv.ParseInt(orgIDStr, 10, 64)
	if err != nil {
		t.Fatalf("failed to parse GRAFANA_ORG_ID %q: %v", orgIDStr, err)
	}

	return orgID
}

func stateResourceAttribute(s *terraform.State, resourceName, attribute string) (string, error) {
	rs, ok := s.RootModule().Resources[resourceName]
	if !ok {
		return "", fmt.Errorf("resource not found in state: %s", resourceName)
	}

	value, ok := rs.Primary.Attributes[attribute]
	if !ok {
		return "", fmt.Errorf("attribute %s not found for resource %s", attribute, resourceName)
	}

	return value, nil
}

func setGrafanaAuth(req *http.Request) {
	auth := os.Getenv("GRAFANA_AUTH")
	if auth == "" {
		return
	}

	if username, password, ok := strings.Cut(auth, ":"); ok {
		req.SetBasicAuth(username, password)
		return
	}

	req.Header.Set("Authorization", "Bearer "+auth)
}

func provisioningFixturePath(t *testing.T, name string) string {
	t.Helper()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not resolve current file path")
	}

	return filepath.Join(
		filepath.Dir(currentFile),
		"..",
		"..",
		"..",
		"testdata",
		"appplatform",
		"provisioning",
		name,
	)
}
