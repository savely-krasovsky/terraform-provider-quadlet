terraform {
  required_providers {
    quadlet = {
      source = "savely-krasovsky/quadlet"
    }
  }
}

# Both connections verify the host against ~/.ssh/known_hosts.
provider "quadlet" {
  alias = "user"
  host  = "192.0.2.10"
  user  = "homelab"
}

provider "quadlet" {
  alias            = "system"
  host             = "192.0.2.10"
  user             = "root"
  private_key_file = "~/.ssh/quadlet_system"
  scope            = "system"
}

resource "quadlet_deployment" "user_app" {
  provider = quadlet.user
  name     = "example"
  files = {
    "containers/systemd/example.container" = <<-UNIT
      [Container]
      Image=docker.io/library/redis:alpine
      [Install]
      WantedBy=default.target
    UNIT
  }
  restart = ["example.service"]
}

resource "quadlet_deployment" "system_app" {
  provider = quadlet.system
  name     = "example"
  files = {
    "containers/systemd/example.container" = <<-UNIT
      [Container]
      Image=docker.io/library/redis:alpine
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  restart = ["example.service"]
}
