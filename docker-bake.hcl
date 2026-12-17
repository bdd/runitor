variable "RELEASE" {
  default = "$RELEASE"
}

variable "RELBUILD" {
  default = "${RELEASE}"
}

function "major_ver" {
  params = [ver]
  result = "${split(".", ver)[0]}"
}

group "default" {
  targets = ["ubuntu", "debian", "alpine"]
}

target "common" {
  args = {
    RELEASE = "${RELEASE}"
    RELBUILD = "${RELBUILD}"
  }
  platforms = ["linux/amd64", "linux/arm64/v8", "linux/arm/v7"]
  dockerfile = "Containerfile"
  output = ["type=registry"]
  attest = [
    "type=sbom",
    "type=provenance,mode=max"
  ]
}

target "ubuntu" {
  inherits = ["common"]
  args = {
    RUNTIME_IMG = "ubuntu:latest"
  }

  tags = [
    "runitor/runitor:${major_ver(RELEASE)}-ubuntu",
    "runitor/runitor:${RELEASE}-ubuntu",
    "runitor/runitor:ubuntu",
    "ghcr.io/bdd/runitor:${major_ver(RELEASE)}-ubuntu",
    "ghcr.io/bdd/runitor:${RELEASE}-ubuntu",
    "ghcr.io/bdd/runitor:ubuntu",

    "runitor/runitor:${major_ver(RELEASE)}",
    "runitor/runitor:${RELEASE}",
    "runitor/runitor:latest",
    "ghcr.io/bdd/runitor:${major_ver(RELEASE)}",
    "ghcr.io/bdd/runitor:${RELEASE}",
    "ghcr.io/bdd/runitor:latest",
  ]
}

target "debian" {
  inherits = ["common"]
  args = {
    RUNTIME_IMG = "debian:latest"
  }

  tags = [
    "runitor/runitor:${major_ver(RELEASE)}-debian",
    "runitor/runitor:${RELEASE}-debian",
    "runitor/runitor:debian",
    "ghcr.io/bdd/runitor:${major_ver(RELEASE)}-debian",
    "ghcr.io/bdd/runitor:${RELEASE}-debian",
    "ghcr.io/bdd/runitor:debian",
  ]
}

target "alpine" {
  inherits = ["common"]
  args = {
    RUNTIME_IMG = "alpine:latest"
  }

  tags = [
    "runitor/runitor:${major_ver(RELEASE)}-alpine",
    "runitor/runitor:${RELEASE}-alpine",
    "runitor/runitor:alpine",
    "ghcr.io/bdd/runitor:${major_ver(RELEASE)}-alpine",
    "ghcr.io/bdd/runitor:${RELEASE}-alpine",
    "ghcr.io/bdd/runitor:alpine",
  ]
}
