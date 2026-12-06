// node-man in Headlamp: Chains and Nodes, each Node's status and alerts, and the node actions
// (hold, release, restart). Actions are patches made with the signed-in user's own rights.
import { registerRoute, registerSidebarEntry } from '@kinvolk/headlamp-plugin/lib';
import {
  ActionButton,
  ConfirmDialog,
  DetailsGrid,
  Link,
  NameValueTable,
  ResourceListView,
  SectionBox,
  SimpleTable,
  StatusLabel,
} from '@kinvolk/headlamp-plugin/lib/CommonComponents';
import { KubeObject } from '@kinvolk/headlamp-plugin/lib/k8s/cluster';
import { useSnackbar } from 'notistack';
import React from 'react';
import { useParams } from 'react-router-dom';

const group = 'node-man.io/v1alpha1';

class Chain extends KubeObject<any> {
  static kind = 'Chain';
  static apiName = 'chains';
  static apiVersion = group;
  static isNamespaced = true;
  static get detailsRoute() {
    return 'node-man-chain';
  }
  get spec() {
    return this.jsonData.spec;
  }
}

class ChainNode extends KubeObject<any> {
  static kind = 'Node';
  static apiName = 'nodes';
  static apiVersion = group;
  static isNamespaced = true;
  static get detailsRoute() {
    return 'node-man-node';
  }
  get spec() {
    return this.jsonData.spec;
  }
  get status() {
    return this.jsonData.status || {};
  }
}

function Phase({ node }: { node: ChainNode }) {
  const p = node.status.phase || 'Pending';
  const s = p === 'Running' ? 'success' : p === 'Starting' || p === 'Pending' ? '' : 'error';
  return <StatusLabel status={s}>{p}</StatusLabel>;
}

const alerts = (n: ChainNode) => (n.status.alerts || []).join('; ');

function NodesList({ chain }: { chain?: Chain }) {
  return (
    <ResourceListView
      title={chain ? 'Nodes' : 'node-man nodes'}
      resourceClass={ChainNode}
      {...(chain && { namespace: chain.metadata.namespace })}
      columns={[
        'name',
        ...(chain ? [] : (['namespace'] as const)),
        { id: 'chain', label: 'Chain', getValue: (n: ChainNode) => n.spec.chain },
        { id: 'role', label: 'Role', getValue: (n: ChainNode) => n.spec.role },
        { id: 'host', label: 'Host', getValue: (n: ChainNode) => n.spec.host },
        {
          id: 'phase',
          label: 'Phase',
          getValue: (n: ChainNode) => n.status.phase,
          render: (n: ChainNode) => <Phase node={n} />,
        },
        { id: 'height', label: 'Height', getValue: (n: ChainNode) => n.status.fields?.height },
        { id: 'peers', label: 'Peers', getValue: (n: ChainNode) => n.status.fields?.peers },
        { id: 'held', label: 'Held', getValue: (n: ChainNode) => n.status.held },
        { id: 'image', label: 'Image', getValue: (n: ChainNode) => n.status.image },
        { id: 'upgrade', label: 'Waits for', getValue: (n: ChainNode) => n.status.pendingUpgrade },
        { id: 'alerts', label: 'Alerts', getValue: alerts },
        'age',
      ]}
      {...(chain && {
        filterFunction: (n: ChainNode) => n.spec.chain === chain.metadata.name,
      })}
    />
  );
}

// One node action: a button, a confirmation, then a merge patch of the Node.
function Action(props: {
  node: ChainNode;
  label: string;
  icon: string;
  confirm: string;
  patch: object;
}) {
  const { node, label, icon, confirm, patch } = props;
  const [open, setOpen] = React.useState(false);
  const { enqueueSnackbar } = useSnackbar();
  return (
    <>
      <ActionButton description={label} icon={icon} onClick={() => setOpen(true)} />
      <ConfirmDialog
        open={open}
        title={`${label}: ${node.metadata.name}`}
        description={confirm}
        handleClose={() => setOpen(false)}
        onConfirm={() => {
          setOpen(false);
          node
            .patch(patch)
            .then(() => enqueueSnackbar(`${label}: ${node.metadata.name}`, { variant: 'success' }))
            .catch((e: Error) => enqueueSnackbar(`${label} failed: ${e}`, { variant: 'error' }));
        }}
      />
    </>
  );
}

function nodeActions(n: ChainNode) {
  const now = new Date().toISOString();
  const out = [
    n.spec.hold ? (
      <Action
        key="unhold"
        node={n}
        label="End maintenance"
        icon="mdi:play"
        confirm="Start the node software again."
        patch={{ spec: { hold: false } }}
      />
    ) : (
      <Action
        key="hold"
        node={n}
        label="Maintenance stop"
        icon="mdi:pause"
        confirm="Stop the node software and keep it stopped (spec.hold). A validator stops signing."
        patch={{ spec: { hold: true } }}
      />
    ),
    <Action
      key="restart"
      node={n}
      label="Restart"
      icon="mdi:restart"
      confirm="Restart the node software (the pod stays)."
      patch={{ metadata: { annotations: { 'node-man.io/restart': now } } }}
    />,
  ];
  if (n.status.held && n.status.held !== 'maintenance') {
    out.push(
      <Action
        key="release"
        node={n}
        label="Release guard hold"
        icon="mdi:lock-open-variant"
        confirm={`Held: ${n.status.held}. If a double-sign guard stopped it, stop the other copy of this key first: two copies running sign twice and get slashed.`}
        patch={{ metadata: { annotations: { 'node-man.io/release': now } } }}
      />
    );
  }
  return out;
}

function NodeDetail() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  return (
    <DetailsGrid
      resourceType={ChainNode}
      name={name}
      namespace={namespace}
      withEvents
      actions={(n: ChainNode) => (n ? nodeActions(n) : [])}
      extraInfo={(n: ChainNode) =>
        n && [
          {
            name: 'Chain',
            value: (
              <Link routeName="node-man-chain" params={{ namespace, name: n.spec.chain }}>
                {n.spec.chain}
              </Link>
            ),
          },
          { name: 'Role', value: n.spec.role },
          { name: 'Host', value: n.spec.host },
          { name: 'Phase', value: <Phase node={n} /> },
          { name: 'Held', value: n.status.held, hide: !n.status.held },
          { name: 'Image', value: n.status.image },
          {
            name: 'Waits for upgrade',
            value: n.status.pendingUpgrade,
            hide: !n.status.pendingUpgrade,
          },
          { name: 'Restarts', value: String(n.status.restarts ?? 0) },
          {
            name: 'Last exit code',
            value: String(n.status.lastExit),
            hide: n.status.lastExit === undefined,
          },
          { name: 'Alerts', value: alerts(n), hide: !n.status.alerts?.length },
          {
            name: 'Pod',
            value: (
              <Link routeName="pod" params={{ namespace, name: `${n.metadata.name}-0` }}>
                {`${n.metadata.name}-0`} (logs)
              </Link>
            ),
          },
        ]
      }
      extraSections={(n: ChainNode) =>
        n && [
          {
            id: 'node-man-fields',
            section: (
              <SectionBox title="Status fields">
                <NameValueTable
                  rows={Object.entries(n.status.fields || {})
                    .sort()
                    .map(([k, v]) => ({ name: k, value: String(v) }))}
                />
              </SectionBox>
            ),
          },
        ]
      }
    />
  );
}

function ChainDetail() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  return (
    <DetailsGrid
      resourceType={Chain}
      name={name}
      namespace={namespace}
      extraInfo={(c: Chain) =>
        c && [
          { name: 'Image', value: c.spec.image },
          { name: 'Roles', value: Object.keys(c.spec.roles || {}).join(', ') },
          {
            name: 'Health',
            value:
              c.spec.health &&
              `progress ${c.spec.health.progress}, stuck after ${c.spec.health.stuckAfter || '2m'}`,
          },
          {
            name: 'Snapshots',
            value: c.spec.snapshot && `from roles ${c.spec.snapshot.roles.join(', ')}`,
          },
        ]
      }
      extraSections={(c: Chain) =>
        c && [
          {
            id: 'node-man-upgrades',
            section: (
              <SectionBox title="Upgrades">
                <SimpleTable
                  data={c.spec.upgrades || []}
                  emptyMessage="None"
                  columns={[
                    { label: 'Name', getter: (u: any) => u.name },
                    { label: 'Image', getter: (u: any) => u.image },
                    { label: 'Mode', getter: (u: any) => u.mode },
                    { label: 'Height', getter: (u: any) => u.height ?? '' },
                  ]}
                />
              </SectionBox>
            ),
          },
          { id: 'node-man-nodes', section: <NodesList chain={c} /> },
        ]
      }
    />
  );
}

function ChainsList() {
  return (
    <ResourceListView
      title="node-man chains"
      resourceClass={Chain}
      columns={[
        'name',
        'namespace',
        { id: 'image', label: 'Image', getValue: (c: Chain) => c.spec.image },
        {
          id: 'upgrades',
          label: 'Upgrades',
          getValue: (c: Chain) => (c.spec.upgrades || []).map((u: any) => u.name).join(', '),
        },
        'age',
      ]}
    />
  );
}

registerSidebarEntry({
  parent: null,
  name: 'node-man',
  label: 'node-man',
  url: '/node-man/nodes',
  icon: 'mdi:server-network',
});
registerSidebarEntry({
  parent: 'node-man',
  name: 'node-man-nodes',
  label: 'Nodes',
  url: '/node-man/nodes',
});
registerSidebarEntry({
  parent: 'node-man',
  name: 'node-man-chains',
  label: 'Chains',
  url: '/node-man/chains',
});

registerRoute({
  path: '/node-man/nodes',
  sidebar: 'node-man-nodes',
  name: 'node-man-nodes',
  exact: true,
  component: () => <NodesList />,
});
registerRoute({
  path: '/node-man/nodes/:namespace/:name',
  sidebar: 'node-man-nodes',
  name: 'node-man-node',
  exact: true,
  component: () => <NodeDetail />,
});
registerRoute({
  path: '/node-man/chains',
  sidebar: 'node-man-chains',
  name: 'node-man-chains',
  exact: true,
  component: () => <ChainsList />,
});
registerRoute({
  path: '/node-man/chains/:namespace/:name',
  sidebar: 'node-man-chains',
  name: 'node-man-chain',
  exact: true,
  component: () => <ChainDetail />,
});
