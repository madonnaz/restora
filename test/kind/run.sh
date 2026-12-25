#!/usr/bin/env bash
# Only address a new kind cluster with its own kubeconfig.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
export KUBECONFIG="$work/config"
name=restora-e2e-$(openssl rand -hex 5)
kindctl() { go run sigs.k8s.io/kind@v0.31.0 "$@"; }
cleanup() {
  if [[ $? != 0 && $(kubectl config current-context 2>/dev/null) == "kind-$name" ]]; then
    kubectl get nodes,pods,jobs -o wide || true
    kubectl get bp,bk,vf,rst -o json | jq '.items[] | {kind,name:.metadata.name,status}' || true
    kubectl get events --sort-by=.metadata.creationTimestamp | tail -50 || true
    df -h . || true
  fi
  kindctl delete cluster --name "$name" --kubeconfig "$KUBECONFIG"
  docker image rm "restora-operator:$name" "restora-runner:17-$name" >/dev/null || true
  rm -rf "$work"
}
make generate build images PG=17 TAG="$name"
trap cleanup EXIT
kindctl create cluster --name "$name" --kubeconfig "$KUBECONFIG" --wait 120s
[[ $(kubectl config current-context) == "kind-$name" ]]
kindctl load docker-image --name "$name" restora-operator:"$name" restora-runner:17-"$name"
platform=linux/$(go env GOARCH)
docker pull --platform "$platform" postgres:17-bookworm
docker pull --platform "$platform" bitnamilegacy/minio:latest
docker save --platform "$platform" postgres:17-bookworm bitnamilegacy/minio:latest |
  docker exec -i "$name-control-plane" ctr -n k8s.io images import --platform "$platform" -
if [[ "${RESTORA_TEST_PERCONA:-}" == 1 ]]; then
  kindctl load docker-image --name "$name" restora-percona:dev
  # Check the imported runtime independently of backup data, using an empty volume.
  kubectl apply -f - <<'YAML'
apiVersion: v1
kind: Pod
metadata: {name: percona-runtime}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 1001
    runAsGroup: 1001
    fsGroup: 1001
    seccompProfile: {type: RuntimeDefault}
  containers:
  - name: runtime
    image: restora-percona:dev
    imagePullPolicy: Never
    securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities: {drop: ["ALL"]}
    command: ["/bin/bash", "-ec"]
    args:
    - |
      test -r /usr/share/mysql/english/errmsg.sys
      exec mysqld --no-defaults --initialize-insecure --skip-networking --basedir=/usr --lc-messages-dir=/usr/share/mysql --datadir=/var/lib/mysql/data --tmpdir=/var/lib/mysql
    volumeMounts: [{name: work, mountPath: /var/lib/mysql}]
  volumes: [{name: work, emptyDir: {sizeLimit: 2Gi}}]
YAML
  kubectl logs -f percona-runtime --pod-running-timeout=60s
  kubectl wait --for=jsonpath='{.status.phase}'=Succeeded pod/percona-runtime --timeout=30s
  kubectl delete pod percona-runtime
fi
helm install restora charts/restora --set runners.percona=restora-percona:dev --set image.repository=restora-operator --set image.tag="$name" \
  --set runnerImage="restora-runner:17-$name" --wait --timeout 120s
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout "$work/private.key" -out "$work/public.crt" \
  -subj '/CN=minio' -addext 'subjectAltName=DNS:minio,DNS:localhost' 2>/dev/null
kubectl create secret generic minio-tls --from-file="$work/public.crt" --from-file="$work/private.key"
kubectl create secret generic s3 --from-literal=AWS_ACCESS_KEY_ID=testaccess --from-literal=AWS_SECRET_ACCESS_KEY=testpassword
kubectl create secret generic db --from-literal=DATABASE_URL=postgresql://postgres:test@pg:5432/postgres
kubectl create secret generic recovery --from-literal=DATABASE_URL=postgresql://postgres:test@pg:5432/recovery
kubectl run pg --image postgres:17-bookworm --port 5432 --env=POSTGRES_PASSWORD=test --image-pull-policy=Never
kubectl expose pod pg
kubectl apply -f - <<'YAML'
apiVersion: v1
kind: Pod
metadata: {name: minio, labels: {app: minio}}
spec:
  containers:
  - name: minio
    image: bitnamilegacy/minio:latest
    imagePullPolicy: Never
    command: ["minio","server","--certs-dir","/certs","/tmp/data"]
    env:
    - {name: MINIO_ROOT_USER, value: testaccess}
    - {name: MINIO_ROOT_PASSWORD, value: testpassword}
    ports: [{containerPort: 9000}]
    volumeMounts: [{name: tls, mountPath: /certs}]
  volumes: [{name: tls, secret: {secretName: minio-tls}}]
YAML
kubectl expose pod minio
kubectl wait --for=condition=Ready pod/pg pod/minio --timeout=90s
for i in {1..60}; do
  if kubectl exec pg -- pg_isready -h 127.0.0.1 -U postgres &&
    kubectl exec minio -- mc alias set --insecure local https://localhost:9000 testaccess testpassword; then break; fi
  sleep 1
done
mc() { kubectl exec -i minio -- mc --insecure "$@"; }
mc mb local/backups
kubectl exec pg -- psql -U postgres -v ON_ERROR_STOP=1 -c 'CREATE DATABASE recovery' \
  -c 'CREATE TABLE transient_cache(id integer); INSERT INTO transient_cache VALUES (1); CREATE TABLE orders(id integer); INSERT INTO orders SELECT generate_series(1,1000)'
kubectl apply -f test/kind/policy.yaml
kubectl wait --for=condition=Ready bp/smoke --timeout=150s
if [[ "${RESTORA_TEST_PERCONA:-}" == 1 ]]; then
  docker run --rm -i --network none --entrypoint bash restora-percona:dev < test/percona/fixture.sh |
    mc pipe local/backups/shop/xtrabackup/test-full_backup
  sed -e 's/external-s3/test-storage/' -e 's/namespace: backups/namespace: default/' \
    -e 's/minAge: 15m/minAge: 1s/' -e 's/150Gi/2Gi/' -e 's/enabled: true/enabled: true\
    runOnCreate: true/' \
    examples/existing-percona.yaml > "$work/percona.yaml"
  echo 'CREATE TABLE orders(id INT); INSERT INTO orders VALUES (1);' | gzip | mc pipe local/backups/shop/logical/test.sql.gz
  sed -e 's/external-s3/test-storage/' -e 's/namespace: backups/namespace: default/' \
    -e 's/minAge: 15m/minAge: 1s/' -e 's/150Gi/2Gi/' -e 's/enabled: true/enabled: true\
    runOnCreate: true/' examples/existing-mysql.yaml > "$work/mysql.yaml"
  sleep 2
  kubectl apply -f "$work/mysql.yaml"
  kubectl wait --for=condition=Ready bp/shop-mysql --timeout=120s
  kubectl apply -f "$work/percona.yaml"
  kubectl wait --for=condition=Ready bp/shop-percona --timeout=120s
fi
bin/restora doctor --policy smoke --output json | jq -e '.policy=="smoke"'
bin/restora report --latest --policy smoke --format json | jq -e '.phase=="Succeeded"'
bin/restora restore --plan --policy smoke --output json | jq -e '.backup.scope=="partial" and .backup.checks.passed>0'
kubectl get rst -o json | jq -e '.items|length==0'
restore() { bin/restora restore --policy smoke --latest-verified --target-url-secret recovery --yes --wait --timeout 2m; }
restore
[[ $(kubectl exec pg -- psql -U postgres recovery -Atc 'SELECT count(*) FROM orders') == 1000 ]]
[[ $(kubectl exec pg -- psql -U postgres recovery -Atc 'SELECT count(*) FROM transient_cache') == 0 ]]
manifest=$(mc ls -r local/backups/smoke | awk '/manifest.json$/ {print $NF}')
mc cat "local/backups/smoke/$manifest" | python3 -c 'import json,sys; d=json.load(sys.stdin)["dump"]; assert d["scope"]=="partial" and d["resolved"]["tablesWithoutData"]==["public.transient_cache"]'
if restore; then echo 'Repeated restore was accepted' >&2; exit 1; fi
kubectl get rst -o jsonpath='{.items[*].status.conditions[*].reason}' | grep -q TargetNotEmpty
kubectl exec pg -- pg_dump -U postgres --no-owner --no-acl postgres | gzip | mc pipe local/backups/legacy/payments/sample.sql.gz
sed -e 's/external-s3/test-storage/' -e 's/namespace: backups/namespace: default/' -e 's/minAge: 15m/minAge: 1s/' \
  -e 's/required: true/required: false/' examples/existing-postgres.yaml > "$work/external.yaml"
sleep 2
kubectl apply -f "$work/external.yaml"
kubectl wait --for=condition=Ready bp/legacy-payments --timeout=120s
previous=$(kubectl get bp smoke -o jsonpath='{.status.lastVerifiedBackup.name}')
bin/restora backup --policy smoke --wait-verified --timeout 2m
latest=$(kubectl get bp smoke -o jsonpath='{.status.lastSuccessfulBackup.name}')
[[ -n "$latest" && -n "$previous" && "$latest" != "$previous" ]]
# A manual recheck must execute the policy assertions even for a named backup.
kubectl patch bp smoke --type=json -p='[{"op":"replace","path":"/spec/verification/checks/0/rowCount/min","value":1001}]'
if bin/restora verify --backup "$latest" --wait --timeout 90s; then exit 1; fi
kubectl wait --for=jsonpath='{.status.verification.phase}'=Failed "bk/$latest" --timeout=45s
kubectl wait --for=jsonpath='{.status.lastVerifiedBackup.name}'="$previous" bp/smoke --timeout=45s
kubectl patch bp smoke --type=json -p='[{"op":"replace","path":"/spec/verification/checks/0/rowCount/min","value":1000}]'
bin/restora verify --backup "$latest" --wait --timeout 90s
kubectl wait --for=jsonpath='{.status.lastVerifiedBackup.name}'="$latest" bp/smoke --timeout=45s
kubectl patch bp smoke --type=merge -p '{"spec":{"retention":{"enabled":true,"keepLast":1,"keepLastVerified":1}}}'
kubectl wait --for=jsonpath='{.status.retention.plannedDeletes}'=1 bp/smoke --timeout=45s
[[ $(mc ls -r local/backups/smoke | grep -c backup.dump) == 2 ]]
kubectl patch bp smoke --type=merge -p '{"spec":{"retention":{"dryRun":false}}}'
kubectl wait --for=jsonpath='{.status.stage}'=Pruned "bk/bk-$(kubectl get bp smoke -o jsonpath='{.metadata.uid}')" --timeout=60s
[[ $(mc ls -r local/backups/smoke | grep -c backup.dump) == 1 ]]
mc stat local/backups/legacy/payments/sample.sql.gz
# Replace the last managed object with different bytes of the same size.
dump=$(mc ls -r local/backups/smoke | awk '/backup.dump$/ {print $NF}')
mc cat "local/backups/smoke/$dump" > "$work/copy"
printf 'X' | dd of="$work/copy" bs=1 count=1 conv=notrunc 2>/dev/null
mc pipe "local/backups/smoke/$dump" < "$work/copy"
if bin/restora verify --policy smoke --wait --timeout 90s; then exit 1; fi
kubectl wait --for=condition=Ready=False bp/smoke --timeout=45s
failed=$(kubectl get bp smoke -o jsonpath='{.status.lastVerificationAttempt.name}')
[[ $(kubectl get vf "$failed" -o jsonpath='{.status.checksum}') == Failed ]]
[[ $(kubectl get vf "$failed" -o jsonpath='{.status.conditions[?(@.type=="Succeeded")].reason}') == ChecksumMismatch ]]
[[ -z $(kubectl get bp smoke -o jsonpath='{.status.lastVerifiedBackup.uid}') ]]
bin/restora report --latest --policy smoke --format html >"$work/report.html"
grep -q 'ChecksumMismatch' "$work/report.html"
grep -q ">default/$failed<" "$work/report.html"
echo 'Kubernetes integration passed.'
