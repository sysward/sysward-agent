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
| `sysward_agent_api_key` | (required) | The key from the "Add a host" page. Keep it in a vault. It is passed in the environment of one task whose output is not logged. |
| `sysward_agent_url` | `https://sysward.com` | Your SysWard, or the address of your appliance. Scheme and host only. |
| `sysward_agent_group` | `""` | Put the host in this group when it first registers. |
| `sysward_agent_install_method` | `script` | `script` runs the install script your SysWard serves. `package` installs the `sysward-agent` package from a repository. |

For `sysward_agent_install_method: package`:

| Variable | Default | |
|---|---|---|
| `sysward_agent_repo_url` | (required) | The address that holds `apt/` and `yum/`. Must be https. |
| `sysward_agent_repo_key_url` | `<repo>/sysward-agent-key.asc` | The repositories' public key, armored (yum). |
| `sysward_agent_repo_apt_key_url` | `<repo>/sysward-agent-key.gpg` | The same key, binary (apt). |
| `sysward_agent_package_state` | `present` | `latest` upgrades the package on each run. |
| `sysward_agent_self_update` | `true` | `false`: new agent versions come only from the package manager. |

The script method downloads the install script to a private file and runs it.
Nothing is piped into a shell.

## Test

```
contrib/ansible/tests/run.sh script  http://host.docker.internal:3000 <api key>
contrib/ansible/tests/run.sh package http://host.docker.internal:3000 <api key> <repository address>
```

Runs the role twice against Debian and Rocky Linux containers and fails if the
second run changes anything.
