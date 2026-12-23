# Security

Restora uses a v1alpha1 Kubernetes API. Test recovery on disposable infrastructure before granting access to production backups.

## Reporting a vulnerability

Please do not post exploit details, credentials, dumps or customer data in a public issue. Use GitHub private vulnerability reporting if the repository offers it. Otherwise ask the maintainer for a private channel without disclosing sensitive details. Include the affected commit, environment, impact and a minimal reproduction with synthetic data.

## Operating boundaries

- Limit who can create or modify Restora resources, Jobs, Pods and execution plans. Someone who controls a policy can cause a Job to mount namespace Secrets. Set the chart's Secret, endpoint and role allowlists and enforce network restrictions independently.
- Keep source, recovery and object store credentials separate. Use read-only credentials for existing backups. Restrict write and delete permissions to dedicated prefixes. Protect manifests and verification reports from unauthorized modification.
- Treat SQL archives as executable input. Verify unfamiliar archives in a disposable environment. A matching checksum does not establish who created the archive. Permanent recovery requires a trusted custom archive and a dedicated empty target.
- Protect status, logs and reports as operational metadata. If a verification was interrupted, confirm its outcome before relying on a previous success.
