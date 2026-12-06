# node-man Headlamp plugin

Chains and Nodes in Headlamp: each node's phase, height, peers, hold, image, pending upgrade,
alerts and status fields; the chain's upgrades and nodes; node actions (maintenance stop, end
maintenance, restart, release a guard hold), each confirmed, done as a patch with the signed-in
user's own rights.

Built into the node-man image (Dockerfile) and copied into Headlamp by an init container
(`node-man plugin <dir>`, see `deploy/headlamp/values.yaml`).

Develop (in a container): `npm ci`, `npm run tsc`, `npm run lint`, `npm run build`.
