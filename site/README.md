# Restora website

Open [public/index.html](public/index.html) directly in a browser. The static files have no runtime dependencies. The demo uses fixed sample results and never calls S3 or Kubernetes.

Run these checks at the repository root before pushing.

```sh
python3 site/check.py
node --check site/public/app.js
```

Keep the manifests in sync with the examples directory. The Percona cloud variant changes only the format and match pattern. When replacing the logo, update both the project asset and its copy in public.

For deployment, select GitHub Actions under Settings → Pages in the repository. The Pages workflow publishes only the public directory on website changes pushed to main or on a manual main run. Pull requests only run checks. Relative paths support the default project URL. Configure a custom domain only after verifying ownership.
