package update

// PublicKey verifies release manifests. Its private half is the VF_SIGNING_KEY
// GitHub Actions secret. To rotate: vfrelease keygen, update both, cut a release.
const PublicKey = "Y+8laI0c4/IiBnLRzcm1OKrOwyqZFizWfkEF6FsIcIQ="
