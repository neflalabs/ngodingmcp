package updater

// ReleasePublicKeyBase64 holds the base64-encoded Ed25519 public key used to
// verify checksums.txt.sig on GitHub Releases. It can be set here or injected
// at link time via:
//
//	-ldflags "-X ngodingmcp/internal/updater.ReleasePublicKeyBase64=<base64>"
//
// When empty, Apply refuses to replace the binary (fail-closed) until a
// signing keypair is configured in GitHub Secrets and embedded in the build.
var ReleasePublicKeyBase64 = "QcB9ZPbSF0AbpA0yHrE/PgiPRGNdFKz1+5OVMo26a2M="
