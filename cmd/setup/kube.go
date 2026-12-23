package main

import (
	"fmt"
	"strings"
)

// The Kubernetes form of the same install. The program and the store keep
// files of their own, so each runs as one copy and is stopped before a new
// one starts.

const kubeSecrets = `apiVersion: v1
kind: Namespace
metadata: {name: clan-operator}
---
apiVersion: v1
kind: Secret
metadata: {name: keys, namespace: clan-operator}
stringData:
  payer.env: |
    SESSION_OPERATOR_SECRET=%s
  STORE_SEED: "%s"
`

const kubeFile = `apiVersion: v1
kind: ConfigMap
metadata: {name: access, namespace: clan-operator}
data:
  access.json: |
    %[1]s
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: clan-operator}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Gi}}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: store, namespace: clan-operator}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Gi}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: operator, namespace: clan-operator}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector: {matchLabels: {app: operator}}
  template:
    metadata: {labels: {app: operator}}
    spec:
      enableServiceLinks: false
      securityContext: {fsGroup: 10001}
      containers:
        - name: operator
          image: %[2]s
          command:
            - operator
            - -addr=0.0.0.0:8490
            - -clan=%[3]s
            - -from=%[4]d
            - -history=%[5]s
            - -store=http://store:8470
            - -dir=/data
            - -env=/keys/payer.env
            - -payer=operator
            - -page=http://page:8741
          env: [{name: CLAN_VERSION, value: "%[2]s"}]
          ports: [{containerPort: 8490}]
          volumeMounts:
            - {name: data, mountPath: /data}
            - {name: keys, mountPath: /keys, readOnly: true}
      volumes:
        - name: data
          persistentVolumeClaim: {claimName: data}
        - name: keys
          secret:
            secretName: keys
            defaultMode: 0440
            items: [{key: payer.env, path: payer.env}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: store, namespace: clan-operator}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector: {matchLabels: {app: store}}
  template:
    metadata: {labels: {app: store}}
    spec:
      enableServiceLinks: false
      securityContext: {fsGroup: 10001}
      containers:
        - name: store
          image: %[2]s
          command: [storage, serve]
          env:
            - {name: ADDR, value: "0.0.0.0:8470"}
            - {name: DATA, value: /data}
            - {name: ACCESS, value: /config/access.json}
            - {name: SELF_URL, value: "http://store:8470"}
            - name: STORE_SEED
              valueFrom: {secretKeyRef: {name: keys, key: STORE_SEED}}
          ports: [{containerPort: 8470}]
          volumeMounts:
            - {name: store, mountPath: /data}
            - {name: access, mountPath: /config, readOnly: true}
      volumes:
        - name: store
          persistentVolumeClaim: {claimName: store}
        - name: access
          configMap: {name: access}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: page, namespace: clan-operator}
spec:
  replicas: 1
  selector: {matchLabels: {app: page}}
  template:
    metadata: {labels: {app: page}}
    spec:
      enableServiceLinks: false
      containers:
        - name: page
          image: %[6]s
          env:
            - {name: OPERATOR, value: "http://operator:8490"}
            - {name: NO_DEMO, value: "1"}
            - {name: PORT, value: "8741"}
          ports: [{containerPort: 8741}]
---
apiVersion: v1
kind: Service
metadata: {name: operator, namespace: clan-operator}
spec:
  selector: {app: operator}
  ports: [{port: 8490}]
---
apiVersion: v1
kind: Service
metadata: {name: store, namespace: clan-operator}
spec:
  selector: {app: store}
  ports: [{port: 8470}]
---
apiVersion: v1
kind: Service
metadata: {name: page, namespace: clan-operator}
spec:
  selector: {app: page}
  ports: [{port: 8741}]
---
# https: needs an ingress controller, and cert-manager with a
# ClusterIssuer of the name below.
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: page
  namespace: clan-operator
  annotations: {cert-manager.io/cluster-issuer: "%[7]s"}
spec:
  tls: [{hosts: ["%[8]s"], secretName: page-tls}]
  rules:
    - host: "%[8]s"
      http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: page, port: {number: 8741}}}
`

// image reads one image's name from the version list.
func imageName(key string) string {
	for _, line := range strings.Split(versions, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return v
		}
	}
	return ""
}

// kube returns the two files of a Kubernetes install: the keys, and all
// the rest.
func kube(
	o options, payer, seed, access, past string, from int64,
) map[string]string {
	return map[string]string{
		"kube/1-keys.yaml": fmt.Sprintf(kubeSecrets, payer, seed),
		"kube/2-operator.yaml": fmt.Sprintf(kubeFile, access,
			imageName("CLAN_IMAGE"), o.clans, from, past,
			imageName("PAGE_IMAGE"), o.issuer, o.host),
	}
}
