# Restora website

Open [public/index.html](public/index.html) directly in a browser. The static files have no runtime dependencies. The demo uses fixed sample results and never calls S3 or Kubernetes.

The five PostgreSQL scenarios replay standalone verification reports from synthetic fixtures in `test/standalone/run.sh`. The two additional simulations have no report files. To refresh the recordings, create an empty local directory under `bin` and run `RESTORA_SAMPLE_DIR="$PWD/bin/samples" make e2e-standalone PG=17` with that directory. Review both HTML and JSON for sensitive paths and values before copying the ten files to `public`. Update the corresponding times in `public/app.js` and `public/index.html`. Only publish synthetic data.

Run these checks at the repository root before pushing.

```sh
python3 site/check.py
node --check site/public/app.js
```

Keep the manifests in sync with the examples directory. The Percona cloud variant changes only the format and match pattern. When replacing the logo, update both the project asset and its copy in public.

For deployment, select GitHub Actions under Settings → Pages in the repository. The Pages workflow publishes only the public directory on website changes pushed to main or on a manual main run. Pull requests only run checks. Relative paths support the default project URL. Configure a custom domain only after verifying ownership.

The public [agent index](public/llms.txt) links to the [quick reference](public/agents.md) and raw source files. Keep version-specific examples separate from main. The index, sitemap, canonical URLs and structured metadata use the GitHub Pages project path. Update them together if the domain changes. The offline checker validates local targets. Check pinned tag URLs against Git before publication.
