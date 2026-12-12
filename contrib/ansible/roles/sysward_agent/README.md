# sysward_agent

Installs the SysWard agent and connects the host to SysWard. Debian, Ubuntu
and the Red Hat family (RHEL, Rocky Linux, AlmaLinux).

Not on Ansible Galaxy. Copy `contrib/ansible/roles/sysward_agent` into your
roles path.

```yaml
- hosts: all
  become: true
  roles:
    - role: sysward_agent
      vars:
        sysward_agent_api_key: "{{ vault_sysward_api_key }}"
        sysward_agent_group: Web
```

A host that is already connected is left as it is, so the role can run on
every play.

## Variables

| Variable | Default | |
|---|---|---|
| `sysward_agent_api_key` | (required) | The key from the "Add a host" page. Keep it in a vault. It reaches the host in a private file (mode 0600) that is removed afterwards, not in an environment variable or a command line. Tasks that handle it do not log. |
| `sysward_agent_url` | `https://sysward.com` | Your SysWard, or the address of your appliance. Scheme and host only. Must be https; plain http is accepted only for `localhost`, `127.0.0.1` and `[::1]`. |
| `sysward_agent_ca_file` | (empty) | For an appliance whose certificate was signed by an authority of your own: that authority's certificate, a PEM file on the machine that runs Ansible. The `script` method checks the download of the install script against it. It is not added to the hosts' trusted authorities. |
| `sysward_agent_group` | `""` | Put the host in this group when it first registers. |
| `sysward_agent_install_method` | `script` | `script` runs the install script your SysWard serves. `package` installs the `sysward-agent` package from a repository. |

For `sysward_agent_install_method: package`:

| Variable | Default | |
|---|---|---|
| `sysward_agent_repo_url` | (required) | The address that holds `apt/` and `yum/`. Must be https. |
| `sysward_agent_repo_key_fingerprint` | (required) | The full fingerprint (40 hex digits) of the repositories' signing key. Take it from the SysWard documentation, not from the repository. The key fetched from the repository is installed only if it is exactly this key. |
| `sysward_agent_repo_key_url` | `<repo>/sysward-agent-key.asc` | The repositories' public key, armored (yum). |
| `sysward_agent_repo_apt_key_url` | `<repo>/sysward-agent-key.gpg` | The same key, binary (apt). |
| `sysward_agent_package_state` | `present` | `latest` upgrades the package on each run. |
| `sysward_agent_self_update` | `false` | `true` also lets the agent replace itself with a release it downloads, which the package signature does not cover. By default new versions come only from the package manager. |

The script method downloads the install script to a private file and runs it.
Nothing is piped into a shell.

## Test

```
SYSWARD_TEST_API_KEY=<api key> contrib/ansible/tests/run.sh script  https://sysward.example.com
SYSWARD_TEST_API_KEY=<api key> contrib/ansible/tests/run.sh package https://sysward.example.com <repository address>
```

The key is read from the environment (or `SYSWARD_TEST_API_KEY_FILE`), not
from the arguments. For the package method the repository must be signed, and
the test gives the role the fingerprint of its key. See the top of `run.sh`
for testing against a SysWard on the same machine over http.

Runs the role twice against Debian and Rocky Linux containers and fails if the
second run changes anything.
