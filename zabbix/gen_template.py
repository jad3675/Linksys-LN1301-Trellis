#!/usr/bin/env python3
"""Generates trellis_snmp.yaml, the Zabbix 7.0+ template for TRELLIS-MIB.

UUIDs are derived from names so re-running keeps them stable (Zabbix
matches template entities by UUID on re-import). They carry v4 version
and variant bits because Zabbix's importer insists on that format.
"""
import uuid, yaml, sys, os

T = 'Trellis mesh node by SNMP'
B = '1.3.6.1.4.1.8072.9999.9999.4747'

def uid(*parts):
    b = bytearray(uuid.uuid5(uuid.NAMESPACE_URL, 'trellis-zabbix/' + '/'.join(parts)).bytes)
    b[6] = (b[6] & 0x0f) | 0x40
    b[8] = (b[8] & 0x3f) | 0x80
    return uuid.UUID(bytes=bytes(b)).hex

def tags(**kw):
    return [{'tag': k, 'value': v} for k, v in kw.items()]

def snmp_get(name, oid, key, delay='1m', value_type=None, units=None, valuemap=None, desc=None, pre=None, history=None, trends=None, triggers=None, component='system'):
    it = {'uuid': uid('item', key), 'name': name, 'type': 'SNMP_AGENT', 'snmp_oid': f'get[{B}.{oid}]', 'key': key}
    if delay != '1m': it['delay'] = delay
    if history: it['history'] = history
    if value_type: it['value_type'] = value_type
    if value_type in ('CHAR', 'TEXT', 'LOG') or trends == '0': it['trends'] = '0'
    if units: it['units'] = units
    if desc: it['description'] = desc
    if valuemap: it['valuemap'] = {'name': valuemap}
    if pre: it['preprocessing'] = pre
    it['tags'] = tags(component=component)
    if triggers: it['triggers'] = triggers
    return it

def trig(name, expr, prio, desc=None, event_name=None, manual=False, opdata=None, scope='availability', **extra):
    t = {'uuid': uid('trigger', name), 'expression': expr, 'name': name}
    if event_name: t['event_name'] = event_name
    if opdata: t['opdata'] = opdata
    t['priority'] = prio
    if desc: t['description'] = desc
    if manual: t['manual_close'] = 'YES'
    t.update(extra)
    t.setdefault('tags', tags(scope=scope))
    return t

def heartbeat(h='12h'):
    return [{'type': 'DISCARD_UNCHANGED_HEARTBEAT', 'parameters': [h]}]

def walk_master(name, key, oid, desc):
    return {'uuid': uid('item', key), 'name': name, 'type': 'SNMP_AGENT', 'snmp_oid': f'walk[{B}.{oid}]',
            'key': key, 'history': '0', 'value_type': 'TEXT', 'trends': '0', 'description': desc,
            'tags': tags(component='raw')}

def proto(rule, name, key, master, oid_col, value_type=None, units=None, valuemap=None, pre_extra=None, desc=None, triggers=None, component='network', extra_tags=None):
    it = {'uuid': uid('proto', rule, key), 'name': name, 'type': 'DEPENDENT', 'key': key, 'delay': '0'}
    if value_type: it['value_type'] = value_type
    if value_type in ('CHAR', 'TEXT'): it['trends'] = '0'
    if units: it['units'] = units
    if desc: it['description'] = desc
    if valuemap: it['valuemap'] = {'name': valuemap}
    it['preprocessing'] = [{'type': 'SNMP_WALK_VALUE', 'parameters': [f'{B}.{oid_col}.{{#SNMPINDEX}}', '0']}] + (pre_extra or [])
    it['master_item'] = {'key': master}
    tg = tags(component=component)
    for k, v in (extra_tags or {}).items(): tg.append({'tag': k, 'value': v})
    it['tags'] = tg
    if triggers: it['trigger_prototypes'] = triggers
    return it

def lld(name, key, master, macros, protos, desc, lifetime=None, status=None, filt=None):
    params = []
    for m, oid, fmt in macros:
        params += [m, f'{B}.{oid}', fmt]
    r = {'uuid': uid('lld', key), 'name': name, 'type': 'DEPENDENT', 'key': key, 'delay': '0'}
    if status: r['status'] = status
    if filt: r['filter'] = filt
    if lifetime: r['lifetime'] = lifetime
    r['description'] = desc
    r['item_prototypes'] = protos
    r['master_item'] = {'key': master}
    r['preprocessing'] = [{'type': 'SNMP_WALK_TO_JSON', 'parameters': params},
                          {'type': 'DISCARD_UNCHANGED_HEARTBEAT', 'parameters': ['1h']}]
    return r

def ref(key):
    return f'/{T}/{key}'

# ------------------------------------------------------------------ scalars

items = [
    snmp_get('Node name', '1.1.2.0', 'trellis.node.name', delay='15m', value_type='CHAR', pre=heartbeat(),
             desc='MIB: TRELLIS-MIB\nNode name, also its hostname.'),
    snmp_get('Node role', '1.1.3.0', 'trellis.node.role', valuemap='TRELLIS-MIB::trellisNodeRole',
             desc='MIB: TRELLIS-MIB\nseeking: not adopted; member; primary.', pre=heartbeat('1h'),
             triggers=[trig('Trellis: Node is not part of a network', f'last({ref("trellis.node.role")})=1', 'WARNING',
                            desc='The node has no network: it was removed, left, or was reset. Adopt it from the primary or remove the host.')]),
    snmp_get('Firmware version', '1.1.4.0', 'trellis.node.firmware', delay='1h', value_type='CHAR', pre=heartbeat(),
             triggers=[trig('Trellis: Firmware version has changed',
                            f'last({ref("trellis.node.firmware")},#1)<>last({ref("trellis.node.firmware")},#2) and length(last({ref("trellis.node.firmware")}))>0',
                            'INFO', event_name='Trellis: Firmware version has changed (new version: {ITEM.VALUE})', manual=True, scope='notice',
                            desc='Acknowledge to close the problem manually.')]),
    snmp_get('Network name', '1.1.5.0', 'trellis.network.name', delay='1h', value_type='CHAR', pre=heartbeat()),
    snmp_get('Configuration version', '1.1.6.0', 'trellis.config.version', pre=heartbeat('1h'),
             desc='MIB: TRELLIS-MIB\nVersion of the network configuration this node runs.'),
    snmp_get('Configuration state', '1.1.7.0', 'trellis.config.state', valuemap='TRELLIS-MIB::trellisConfigState', pre=heartbeat('1h'),
             triggers=[
                 trig('Trellis: Configuration failed to apply', f'last({ref("trellis.config.state")})=3', 'AVERAGE',
                      desc='The last configuration could not be applied, or a backhaul change was rolled back. See "Nodes" in the Trellis UI or logread on the node.'),
                 trig('Trellis: Configuration has been verifying for too long', f'min({ref("trellis.config.state")},10m)=2', 'WARNING',
                      desc='A backhaul change normally verifies within three minutes.'),
             ]),
    snmp_get('Primary node', '1.1.8.0', 'trellis.primary.name', delay='5m', value_type='CHAR', pre=heartbeat(),
             triggers=[trig('Trellis: Primary node has changed',
                            f'last({ref("trellis.primary.name")},#1)<>last({ref("trellis.primary.name")},#2) and length(last({ref("trellis.primary.name")}))>0',
                            'INFO', event_name='Trellis: Primary node has changed (now: {ITEM.VALUE})', manual=True, scope='notice',
                            desc='Someone promoted another node. Acknowledge to close.')]),
    snmp_get('Wi-Fi clients', '1.1.9.0', 'trellis.clients', component='wireless', desc='MIB: TRELLIS-MIB\nStations associated with this node.'),
    snmp_get('Wired clients', '1.1.14.0', 'trellis.clients.wired', component='network',
             desc='MIB: TRELLIS-MIB\nDevices on this node\'s edge Ethernet ports seen in the last five minutes.'),
    snmp_get('Mesh neighbours', '1.1.10.0', 'trellis.mesh.neighbors', component='wireless',
             triggers=[trig('Trellis: Too few mesh neighbours', f'max({ref("trellis.mesh.neighbors")},10m)<{{$TRELLIS.MESH.NEIGHBORS.MIN}}', 'WARNING',
                            opdata='Neighbours: {ITEM.LASTVALUE1}', desc='The node sees fewer mesh peers than {$TRELLIS.MESH.NEIGHBORS.MIN}. Set the macro to 0 on single-node networks or wired-only nodes.')]),
    snmp_get('CPU busy', '1.1.11.0', 'trellis.cpu', units='%', component='cpu',
             triggers=[trig('Trellis: High CPU utilization', f'min({ref("trellis.cpu")},5m)>{{$TRELLIS.CPU.MAX}}', 'WARNING',
                            event_name='Trellis: High CPU utilization (over {$TRELLIS.CPU.MAX}% for 5m)', opdata='Current: {ITEM.LASTVALUE1}', scope='performance')]),
    snmp_get('Wired uplink', '1.1.12.0', 'trellis.wired', valuemap='SNMPv2-TC::TruthValue', pre=heartbeat('1h'), component='network'),
    snmp_get('Time since contact with the primary', '1.1.13.0', 'trellis.primary.contact.age', units='s',
             desc='MIB: TRELLIS-MIB\nOn a member: seconds since the last successful exchange with the primary. Always 0 on the primary.'),
    snmp_get('Sticky clients', '1.1.15.0', 'trellis.clients.sticky', component='wireless',
             desc='MIB: TRELLIS-MIB\nWi-Fi clients holding on to a distant node at a weak signal for two minutes or more. Known on the primary only; 0 on members.',
             triggers=[trig('Trellis: Sticky clients for over an hour', f'min({ref("trellis.clients.sticky")},1h)>={{$TRELLIS.STICKY.MAX}}', 'INFO',
                            opdata='Sticky: {ITEM.LASTVALUE1}', scope='performance',
                            desc='At least {$TRELLIS.STICKY.MAX} clients have been sticky for an hour. See Radios in the Trellis UI; turning client steering on may help.')]),
    {
        'uuid': uid('item', 'trellis.traps'), 'name': 'Trellis notifications', 'type': 'SNMP_TRAP',
        'key': 'snmptrap["trellis[A-Z]|4747[.]0[.][0-9]"]', 'delay': '0', 'history': '30d',
        'value_type': 'LOG', 'trends': '0',
        'description': 'Notifications from TRELLIS-MIB. Only the primary sends them, so only the host of the current primary receives any.',
        'logtimefmt': 'hh:mm:sszyyyy/MM/dd',
        'tags': tags(component='traps'),
    },
]

# Trap triggers: one problem per node (or link), closed by the matching
# recovery notification. The node name is taken from the varbind, which
# snmptrapd prints either symbolically or numerically.
TK = items[-1]['key']
name_tag = '{{ITEM.VALUE}.regsub("(trellisNotifyNodeName|4747[.]1[.]6[.]1)[.]0[^\\"]*\\"([^\\"]*)\\"", "\\2")}'
peer_tag = '{{ITEM.VALUE}.regsub("(trellisNotifyPeerName|4747[.]1[.]6[.]3)[.]0[^\\"]*\\"([^\\"]*)\\"", "\\2")}'
def trap_trig(name, problem, recovery, prio, desc, corr_tag, corr_value, manual=True):
    t = {'uuid': uid('trigger', name),
         'expression': f'find({ref(TK)},,"regexp","{problem}")=1',
         'name': name, 'event_name': name.replace('{NODE}', name_tag).replace('{PEER}', peer_tag)}
    t['name'] = name.replace(' {NODE}', '').replace(' / {PEER}', '')
    if recovery:
        t['recovery_mode'] = 'RECOVERY_EXPRESSION'
        t['recovery_expression'] = f'find({ref(TK)},,"regexp","{recovery}")=1'
        t['correlation_mode'] = 'TAG_VALUE'
        t['correlation_tag'] = corr_tag
    else:
        t['recovery_mode'] = 'NONE'
    t['type'] = 'MULTIPLE'
    t['priority'] = prio
    t['description'] = desc
    if manual: t['manual_close'] = 'YES'
    t['tags'] = [{'tag': corr_tag, 'value': corr_value}, {'tag': 'scope', 'value': 'availability' if recovery else 'notice'}]
    return t

items[-1]['triggers'] = [
    trap_trig('Trellis: Node {NODE} is down (trap)', 'trellisNodeDown|4747[.]0[.]1[^0-9]', 'trellisNodeUp|4747[.]0[.]2[^0-9]', 'HIGH',
              'The primary reports that a node stopped reporting. Closed by the matching node-up notification. The polled "Node ... is offline" trigger on the primary covers the same condition; disable one of the two if you get both.',
              'node', name_tag),
    trap_trig('Trellis: Backhaul {NODE} / {PEER} degraded (trap)', 'trellisBackhaulDegraded|4747[.]0[.]3[^0-9]', 'trellisBackhaulRecovered|4747[.]0[.]4[^0-9]', 'WARNING',
              'A mesh link stayed below the TQ or signal threshold set in the Trellis SNMP settings for 90 seconds.',
              'link', name_tag + '/' + peer_tag),
    trap_trig('Trellis: Primary changed to {NODE} (trap)', 'trellisPrimaryChanged|4747[.]0[.]7[^0-9]', None, 'INFO',
              'A node was promoted to primary. Acknowledge to close.', 'node', name_tag),
    trap_trig('Trellis: Test notification from {NODE} (trap)', 'trellisTest|4747[.]0[.]8[^0-9]', None, 'INFO',
              'Sent with "Send test trap" in the Trellis SNMP settings. Acknowledge to close.', 'node', name_tag),
    trap_trig('Trellis: Radar moved {NODE} off its channel (trap)', 'trellisRadarDetected|4747[.]0[.]9[^0-9]', None, 'INFO',
              'A radio on a DFS channel moved away after detecting radar. The channel planner avoids that channel on that node for a week. Acknowledge to close.', 'node', name_tag),
    trap_trig('Trellis: Radio changes applied (trap)', 'trellisRadioPlanApplied|4747[.]0[.]10[^0-9]', None, 'INFO',
              'Channel or transmit power changes from a radio plan were applied (by the admin or after a nightly survey). The trap text lists them. Acknowledge to close.', 'network', 'radio-plan'),
    trap_trig('Trellis: Configuration restored (trap)', 'trellisConfigRestored|4747[.]0[.]11[^0-9]', None, 'WARNING',
              'An earlier configuration version, or an exported configuration, was restored. Acknowledge to close.', 'network', 'config-restore'),
    trap_trig('Trellis: Firmware fell back on {NODE} (trap)', 'trellisFirmwareFallback|4747[.]0[.]12[^0-9]', None, 'HIGH',
              'New firmware did not come up on the node (it could not rejoin in time, or did not boot), and the node went back to its previous firmware. The trap text names both versions. Check the node\'s logs before trying that firmware again. Acknowledge to close.', 'node', name_tag),
]

# ------------------------------------------------------------------ tables

items += [
    walk_master('SNMP walk radios', 'trellis.radio.walk', '1.2.1', 'MIB: TRELLIS-MIB\nWalk of trellisRadioTable, used by radio discovery.'),
    walk_master('SNMP walk mesh links', 'trellis.link.walk', '1.3.1', 'MIB: TRELLIS-MIB\nWalk of trellisLinkTable, used by mesh link discovery.'),
    walk_master('SNMP walk clients', 'trellis.client.walk', '1.4.1', 'MIB: TRELLIS-MIB\nWalk of trellisClientTable, used by client discovery.'),
    walk_master('SNMP walk cluster nodes', 'trellis.cluster.walk', '1.5.1', 'MIB: TRELLIS-MIB\nWalk of trellisClusterNodeTable (filled on the primary only).'),
]

radio = lld('Radio discovery', 'trellis.radio.discovery', 'trellis.radio.walk',
    [('{#IFNAME}', '1.2.1.2', '0'), ('{#ROLE}', '1.2.1.4', '0'), ('{#BAND}', '1.2.1.5', '0'), ('{#SSID}', '1.2.1.6', '0')],
    [
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Clients', 'trellis.radio.clients[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.10', component='wireless', extra_tags={'interface': '{#IFNAME}'}),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Airtime busy', 'trellis.radio.busy[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.11', value_type='FLOAT', units='%',
              component='wireless', extra_tags={'interface': '{#IFNAME}'}, pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['0.1']}],
              desc='MIB: TRELLIS-MIB\nShare of time the channel was busy over the last sample, by this radio and everything else.'),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Airtime used by other traffic', 'trellis.radio.busy.other[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.12', value_type='FLOAT', units='%',
              component='wireless', extra_tags={'interface': '{#IFNAME}'}, pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['0.1']}],
              desc='MIB: TRELLIS-MIB\nThe part of the busy time not caused by this radio: other networks, interference and, on the backhaul, other nodes talking to each other.',
              triggers=[{'uuid': uid('tproto', 'radio-other'), 'expression': f'min({ref("trellis.radio.busy.other[{#IFNAME}]")},30m)>{{$TRELLIS.AIRTIME.OTHER.MAX}}',
                         'name': 'Trellis: Radio {#IFNAME} ({#SSID}) channel busy with other traffic', 'priority': 'WARNING',
                         'event_name': 'Trellis: Radio {#IFNAME} ({#SSID}) channel over {$TRELLIS.AIRTIME.OTHER.MAX}% busy with other traffic for 30m',
                         'opdata': 'Other: {ITEM.LASTVALUE1}',
                         'description': 'Other networks or interference use much of this channel. A channel survey in the Trellis UI may find a clearer one.',
                         'tags': tags(scope='performance')}]),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Transmit power', 'trellis.radio.txpower[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.13', units='dBm',
              component='wireless', extra_tags={'interface': '{#IFNAME}'}, pre_extra=heartbeat('1h'),
              desc='MIB: TRELLIS-MIB\nTransmit power as the driver reports it.'),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Channel', 'trellis.radio.channel[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.7', component='wireless',
              pre_extra=heartbeat('1h'), extra_tags={'interface': '{#IFNAME}'}),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Width', 'trellis.radio.width[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.8', units='MHz', component='wireless',
              pre_extra=heartbeat('1h'), extra_tags={'interface': '{#IFNAME}'}),
        proto('radio', 'Radio {#IFNAME} ({#SSID}): Operational status', 'trellis.radio.status[{#IFNAME}]', 'trellis.radio.walk', '1.2.1.9',
              valuemap='TRELLIS-MIB::trellisRadioOperStatus', component='wireless', extra_tags={'interface': '{#IFNAME}'},
              triggers=[{'uuid': uid('tproto', 'radio-down'), 'expression': f'last({ref("trellis.radio.status[{#IFNAME}]")})=2',
                         'name': 'Trellis: Radio {#IFNAME} ({#SSID}) is down', 'priority': 'AVERAGE',
                         'description': 'The interface exists but is not up. For the mesh interface this cuts a mesh-only node off.',
                         'tags': tags(scope='availability')}]),
    ],
    'Client access points and the mesh interface, by name.')

TQ_MIN = '{$TRELLIS.MESH.TQ.MIN}'
link = lld('Mesh link discovery', 'trellis.link.discovery', 'trellis.link.walk',
    [('{#PEERMAC}', '1.3.1.2', '2'), ('{#PEERNAME}', '1.3.1.3', '0'), ('{#PEERID}', '1.3.1.4', '0')],
    [
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Quality', 'trellis.link.tq[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.5', value_type='FLOAT', units='%',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['0.392156863']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'},
              desc='batman-adv transmit quality towards the neighbour, as a percentage of 255.',
              triggers=[
                  {'uuid': uid('tproto', 'link-tq'), 'expression': f'max({ref("trellis.link.tq[{#SNMPINDEX}]")},5m)*2.55<{TQ_MIN}',
                   'name': 'Trellis: Mesh link to {#PEERNAME} is degraded',
                   'event_name': 'Trellis: Mesh link to {#PEERNAME} is degraded (quality below ' + TQ_MIN + '/255 for 5m)',
                   'opdata': 'Quality: {ITEM.LASTVALUE1}', 'priority': 'WARNING',
                   'description': 'Packet loss on the mesh hop is high. Move the nodes closer or remove obstacles.',
                   'tags': tags(scope='performance')},
                  {'uuid': uid('tproto', 'link-lost'), 'expression': f'nodata({ref("trellis.link.tq[{#SNMPINDEX}]")},5m)=1',
                   'name': 'Trellis: Mesh link to {#PEERNAME} lost', 'priority': 'AVERAGE', 'manual_close': 'YES',
                   'description': 'The neighbour has not been seen on the mesh for 5 minutes. Close manually if the node was moved or removed on purpose.',
                   'tags': tags(scope='availability')},
              ]),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Signal', 'trellis.link.signal[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.6', value_type='FLOAT', units='dBm',
              component='wireless', extra_tags={'peer': '{#PEERNAME}'},
              triggers=[{'uuid': uid('tproto', 'link-signal'), 'expression': f'max({ref("trellis.link.signal[{#SNMPINDEX}]")},5m)<{{$TRELLIS.MESH.SIGNAL.MIN}}',
                         'name': 'Trellis: Mesh link to {#PEERNAME} has weak signal',
                         'event_name': 'Trellis: Mesh link to {#PEERNAME} has weak signal (below {$TRELLIS.MESH.SIGNAL.MIN} dBm for 5m)',
                         'opdata': 'Signal: {ITEM.LASTVALUE1}', 'priority': 'INFO', 'tags': tags(scope='performance')}]),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): TX rate', 'trellis.link.txrate[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.7', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'}),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): RX rate', 'trellis.link.rxrate[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.8', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'}),
    ],
    'Direct mesh neighbours of this node, by MAC.', lifetime='7d')

CLIENT_MACROS = [('{#MAC}', '1.4.1.2', '2'), ('{#SSID}', '1.4.1.4', '0'), ('{#IP}', '1.4.1.12', '0'), ('{#HOSTNAME}', '1.4.1.13', '0'),
                 ('{#CONN}', '1.4.1.14', '0'), ('{#PORT}', '1.4.1.3', '0')]
def conn_filter(v):
    return {'evaltype': 'AND', 'conditions': [{'macro': '{#CONN}', 'value': f'^{v}$', 'formulaid': 'A'}]}

client = lld('Client discovery', 'trellis.client.discovery', 'trellis.client.walk', CLIENT_MACROS,
    [
        proto('client', 'Client {#MAC} {#HOSTNAME}: Signal', 'trellis.client.signal[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.6', value_type='FLOAT', units='dBm', component='client', extra_tags={'client': '{#MAC}'}),
        proto('client', 'Client {#MAC} {#HOSTNAME}: TX rate', 'trellis.client.txrate[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.7', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='client', extra_tags={'client': '{#MAC}'}),
        proto('client', 'Client {#MAC} {#HOSTNAME}: Traffic to client', 'trellis.client.out[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.9', units='bps',
              pre_extra=[{'type': 'CHANGE_PER_SECOND', 'parameters': ['']}, {'type': 'MULTIPLIER', 'parameters': ['8']}], component='client', extra_tags={'client': '{#MAC}'},
              desc='Counter restarts when the client reconnects or roams; those samples are discarded.'),
        proto('client', 'Client {#MAC} {#HOSTNAME}: Traffic from client', 'trellis.client.in[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.10', units='bps',
              pre_extra=[{'type': 'CHANGE_PER_SECOND', 'parameters': ['']}, {'type': 'MULTIPLIER', 'parameters': ['8']}], component='client', extra_tags={'client': '{#MAC}'}),
    ],
    'Wi-Fi clients of this node. Disabled by default: clients come and go and roam between nodes, so each client creates items on every node it visits. Enable it on a host when you want per-client history.',
    lifetime='1d', status='DISABLED', filt=conn_filter(1))

wired = lld('Wired client discovery', 'trellis.wired.discovery', 'trellis.client.walk', CLIENT_MACROS,
    [
        proto('wired', 'Wired {#MAC} {#HOSTNAME}: Idle', 'trellis.wired.idle[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.16',
              valuemap='SNMPv2-TC::TruthValue', component='client', extra_tags={'client': '{#MAC}', 'port': '{#PORT}'},
              desc='true when the bridge has not seen the device for five minutes.'),
        proto('wired', 'Wired {#MAC} {#HOSTNAME}: Port speed', 'trellis.wired.speed[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.17', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000000']}, {'type': 'DISCARD_UNCHANGED_HEARTBEAT', 'parameters': ['1h']}],
              component='client', extra_tags={'client': '{#MAC}', 'port': '{#PORT}'}),
    ],
    'Devices on this node\'s edge Ethernet ports (ports leading to neither the gateway nor another Trellis node). Disabled by default, like client discovery.',
    lifetime='1d', status='DISABLED', filt=conn_filter(2))

# ------------------------------------------------------------------ graphs

COLORS = ['1A7C11', 'F63100', '2774A4', 'A54F10', 'FC6EA3', '6C59DC', 'AC8C14', '611F27']

def gitem(key, i=0, side=None, drawtype=None):
    g = {'color': COLORS[i % len(COLORS)], 'item': {'host': T, 'key': key}}
    if i: g = {'sortorder': str(i), **g}
    if drawtype: g['drawtype'] = drawtype
    if side: g['yaxisside'] = side
    return g

def graph(kind, name, keys, ymin0=False, ymax100=False, sides=None, gtype=None):
    g = {'uuid': uid(kind, name), 'name': name}
    if gtype: g['type'] = gtype
    if ymin0: g['ymin_type_1'] = 'FIXED'
    if ymax100: g['ymax_type_1'] = 'FIXED'
    g['graph_items'] = [gitem(k, i, side=(sides or {}).get(k), drawtype='BOLD_LINE') for i, k in enumerate(keys)]
    return g

radio['graph_prototypes'] = [
    graph('gproto', 'Radio {#IFNAME} ({#SSID}): Clients', ['trellis.radio.clients[{#IFNAME}]'], ymin0=True),
    graph('gproto', 'Radio {#IFNAME} ({#SSID}): Airtime', ['trellis.radio.busy[{#IFNAME}]', 'trellis.radio.busy.other[{#IFNAME}]'], ymin0=True, ymax100=True),
]
link['graph_prototypes'] = [
    graph('gproto', 'Mesh link {#PEERNAME} ({#PEERMAC}): Quality and signal',
          ['trellis.link.tq[{#SNMPINDEX}]', 'trellis.link.signal[{#SNMPINDEX}]'], sides={'trellis.link.signal[{#SNMPINDEX}]': 'RIGHT'}),
    graph('gproto', 'Mesh link {#PEERNAME} ({#PEERMAC}): PHY rate',
          ['trellis.link.txrate[{#SNMPINDEX}]', 'trellis.link.rxrate[{#SNMPINDEX}]'], ymin0=True),
]

cluster = lld('Cluster node discovery', 'trellis.cluster.discovery', 'trellis.cluster.walk',
    [('{#NODEID}', '1.5.1.2', '0'), ('{#NODENAME}', '1.5.1.3', '0')],
    [
        proto('cluster', 'Node {#NODENAME}: Online', 'trellis.cluster.online[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.5', valuemap='SNMPv2-TC::TruthValue',
              component='cluster', extra_tags={'node': '{#NODENAME}'},
              triggers=[{'uuid': uid('tproto', 'node-offline'), 'expression': f'min({ref("trellis.cluster.online[{#NODEID}]")},3m)=2',
                         'name': 'Trellis: Node {#NODENAME} is offline', 'priority': 'HIGH',
                         'description': 'The node has not reported to the primary for 3 minutes. Seen from the primary; the trap trigger covers the same condition.',
                         'tags': tags(scope='availability')}]),
        proto('cluster', 'Node {#NODENAME}: Clients', 'trellis.cluster.clients[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.6', component='cluster', extra_tags={'node': '{#NODENAME}'}),
        proto('cluster', 'Node {#NODENAME}: Configuration version', 'trellis.cluster.version[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.7', component='cluster',
              extra_tags={'node': '{#NODENAME}'}, pre_extra=heartbeat('1h')),
        proto('cluster', 'Node {#NODENAME}: Address', 'trellis.cluster.address[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.8', value_type='CHAR',
              component='cluster', extra_tags={'node': '{#NODENAME}'}, pre_extra=heartbeat('12h')),
        proto('cluster', 'Node {#NODENAME}: Last report', 'trellis.cluster.lastseen[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.9', units='s',
              component='cluster', extra_tags={'node': '{#NODENAME}'}),
        proto('cluster', 'Node {#NODENAME}: Firmware', 'trellis.cluster.firmware[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.10', value_type='CHAR',
              component='cluster', extra_tags={'node': '{#NODENAME}'}, pre_extra=heartbeat('12h')),
    ],
    'Every node of the network, as the primary sees it. Empty on members.', lifetime='7d')

cluster['graph_prototypes'] = [
    graph('gproto', 'Node {#NODENAME}: Clients', ['trellis.cluster.clients[{#NODEID}]'], ymin0=True),
    graph('gproto', 'Node {#NODENAME}: Time since last report', ['trellis.cluster.lastseen[{#NODEID}]'], ymin0=True),
]

# A member running an old configuration while online.
cluster['trigger_prototypes'] = [{
    'uuid': uid('tproto', 'node-firmware'),
    'expression': f'last({ref("trellis.cluster.firmware[{#NODEID}]")})<>last({ref("trellis.node.firmware")}) and length(last({ref("trellis.cluster.firmware[{#NODEID}]")}))>0',
    'name': 'Trellis: Node {#NODENAME} runs different firmware than the primary',
    'opdata': 'Node: {ITEM.LASTVALUE1}, primary: {ITEM.LASTVALUE2}',
    'priority': 'INFO',
    'description': 'Expected during a rollout. If it persists, finish the upgrade from the Firmware page.',
    'tags': tags(scope='notice'),
}, {
    'uuid': uid('tproto', 'node-behind'),
    'expression': f'min({ref("trellis.cluster.version[{#NODEID}]")},15m)<last({ref("trellis.config.version")}) and last({ref("trellis.cluster.online[{#NODEID}]")})=1',
    'name': 'Trellis: Node {#NODENAME} is behind on configuration',
    'opdata': 'Node: {ITEM.LASTVALUE1}, network: {ITEM.LASTVALUE2}',
    'priority': 'WARNING',
    'description': 'The node is online but has not applied the current configuration for 15 minutes. Check its apply error in the Trellis UI.',
    'tags': tags(scope='notice'),
}]

graphs = [
    graph('graph', 'Trellis: Clients', ['trellis.clients', 'trellis.clients.wired'], ymin0=True),
    graph('graph', 'Trellis: CPU busy', ['trellis.cpu'], ymin0=True, ymax100=True),
    graph('graph', 'Trellis: Mesh neighbours', ['trellis.mesh.neighbors'], ymin0=True),
]

# ------------------------------------------------------------------ dashboard
# Widgets on a 72-column grid. Only widget types Zabbix allows on template
# dashboards: item value, graph (classic) and graph prototype.

_refs = iter(f'TR{i:03d}' for i in range(1000))

def w_item(key, x, y, w=12, h=3):
    return {'type': 'item', 'x': str(x), 'y': str(y), 'width': str(w), 'height': str(h), 'fields': [
        {'type': 'ITEM', 'name': 'itemid.0', 'value': {'host': T, 'key': key}},
        {'type': 'STRING', 'name': 'reference', 'value': next(_refs)},
    ]}

def w_graph(name, x, y, w=24, h=5):
    return {'type': 'graph', 'x': str(x), 'y': str(y), 'width': str(w), 'height': str(h), 'fields': [
        {'type': 'GRAPH', 'name': 'graphid.0', 'value': {'host': T, 'name': name}},
        {'type': 'STRING', 'name': 'reference', 'value': next(_refs)},
    ]}

def w_proto(name, x, y, w=72, h=5, columns=2, rows=1):
    f = [{'type': 'GRAPH_PROTOTYPE', 'name': 'graphid.0', 'value': {'host': T, 'name': name}}]
    if columns != 2: f.insert(0, {'type': 'INTEGER', 'name': 'columns', 'value': str(columns)})
    if rows != 1: f.insert(0, {'type': 'INTEGER', 'name': 'rows', 'value': str(rows)})
    f.append({'type': 'STRING', 'name': 'reference', 'value': next(_refs)})
    return {'type': 'graphprototype', 'x': str(x), 'y': str(y), 'width': str(w), 'height': str(h), 'fields': f}

def page(name, widgets):
    for wd in widgets:  # Zabbix omits zero coordinates in its own exports
        if wd.get('x') == '0': del wd['x']
        if wd.get('y') == '0': del wd['y']
    return {'name': name, 'widgets': widgets}

dashboard = {'uuid': uid('dashboard', 'Trellis node'), 'name': 'Trellis node', 'pages': [
    page('Overview', [
        w_item('trellis.node.role', 0, 0), w_item('trellis.node.firmware', 12, 0), w_item('trellis.config.state', 24, 0),
        w_item('trellis.primary.name', 36, 0), w_item('trellis.clients', 48, 0), w_item('trellis.mesh.neighbors', 60, 0),
        w_graph('Trellis: Clients', 0, 3), w_graph('Trellis: CPU busy', 24, 3), w_graph('Trellis: Mesh neighbours', 48, 3),
        w_proto('Mesh link {#PEERNAME} ({#PEERMAC}): Quality and signal', 0, 8, columns=3),
    ]),
    page('Mesh links', [
        w_proto('Mesh link {#PEERNAME} ({#PEERMAC}): Quality and signal', 0, 0, h=10, columns=2, rows=2),
        w_proto('Mesh link {#PEERNAME} ({#PEERMAC}): PHY rate', 0, 10, h=10, columns=2, rows=2),
    ]),
    page('Radios', [
        w_item('trellis.clients.sticky', 0, 0),
        w_proto('Radio {#IFNAME} ({#SSID}): Airtime', 0, 3, h=10, columns=3, rows=2),
        w_proto('Radio {#IFNAME} ({#SSID}): Clients', 0, 13, h=10, columns=3, rows=2),
    ]),
    page('Network (primary only)', [
        w_proto('Node {#NODENAME}: Clients', 0, 0, h=10, columns=3, rows=2),
        w_proto('Node {#NODENAME}: Time since last report', 0, 10, h=10, columns=3, rows=2),
    ]),
]}

template = {
    'uuid': uid('template', T), 'template': T, 'name': T,
    'description': (
        'Trellis mesh Wi-Fi node (https://github.com/jad3675/Linksys-LN1301-Trellis).\n\n'
        'MIBs used: TRELLIS-MIB (on the node at /TRELLIS-MIB.txt in the admin UI, or mibs/ in the repository).\n\n'
        'Link this template to every node, polled at its own address. Also link "Linux by SNMP" for CPU, memory, '
        'storage and interface counters. The primary additionally reports every node (cluster node discovery) and '
        'sends notifications (Trellis notifications item); configure snmptrapd as shown in the Trellis SNMP settings.'),
    'vendor': {'name': 'Trellis', 'version': '7.0-4'},
    'groups': [{'name': 'Templates/Network devices'}],
    'items': items,
    'discovery_rules': [radio, link, client, wired, cluster],
    'tags': tags(**{'class': 'network'}) + [{'tag': 'target', 'value': 'trellis'}],
    'macros': [
        {'macro': '{$TRELLIS.AIRTIME.OTHER.MAX}', 'value': '50', 'description': 'Share of a radio\'s airtime (%) used by other traffic above which to warn (30 minute minimum).'},
        {'macro': '{$TRELLIS.CPU.MAX}', 'value': '90', 'description': 'CPU busy % above which to warn (5 minute minimum).'},
        {'macro': '{$TRELLIS.MESH.NEIGHBORS.MIN}', 'value': '1', 'description': 'Minimum mesh neighbours. Set to 0 for single-node networks or wired-only nodes.'},
        {'macro': '{$TRELLIS.MESH.SIGNAL.MIN}', 'value': '-80', 'description': 'Mesh signal in dBm below which to warn.'},
        {'macro': '{$TRELLIS.MESH.TQ.MIN}', 'value': '150', 'description': 'Mesh TQ (0-255) below which a link is degraded. Same scale as the Trellis SNMP settings.'},
        {'macro': '{$TRELLIS.PRIMARY.CONTACT.MAX}', 'value': '180', 'description': 'Seconds a member may go without reaching the primary.'},
        {'macro': '{$TRELLIS.STICKY.MAX}', 'value': '3', 'description': 'Sticky clients (primary only) that, held for an hour, raise an informational problem.'},
    ],
    'dashboards': [dashboard],
    'valuemaps': [
        {'uuid': uid('vm', 'truth'), 'name': 'SNMPv2-TC::TruthValue', 'mappings': [{'value': '1', 'newvalue': 'true'}, {'value': '2', 'newvalue': 'false'}]},
        {'uuid': uid('vm', 'state'), 'name': 'TRELLIS-MIB::trellisConfigState', 'mappings': [{'value': '1', 'newvalue': 'ok'}, {'value': '2', 'newvalue': 'verifying'}, {'value': '3', 'newvalue': 'failed'}]},
        {'uuid': uid('vm', 'role'), 'name': 'TRELLIS-MIB::trellisNodeRole', 'mappings': [{'value': '1', 'newvalue': 'seeking'}, {'value': '2', 'newvalue': 'member'}, {'value': '3', 'newvalue': 'primary'}]},
        {'uuid': uid('vm', 'oper'), 'name': 'TRELLIS-MIB::trellisRadioOperStatus', 'mappings': [{'value': '1', 'newvalue': 'up'}, {'value': '2', 'newvalue': 'down'}]},
    ],
}

doc = {'zabbix_export': {
    'version': '7.0',
    'template_groups': [{'uuid': uid('group', 'Templates/Network devices'), 'name': 'Templates/Network devices'}],
    'templates': [template],
    'triggers': [
        trig('Trellis: Lost contact with the primary',
             f'min({ref("trellis.primary.contact.age")},5m)>{{$TRELLIS.PRIMARY.CONTACT.MAX}} and last({ref("trellis.node.role")})=2',
             'HIGH', opdata='Last contact: {ITEM.LASTVALUE1} ago',
             desc='This member cannot reach the primary. It keeps serving clients with its current configuration, but changes no longer reach it. If the primary is gone for good, promote a member.'),
    ],
    'graphs': graphs,
}}

# Zabbix matches the group by name; the official templates use this one.
out = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'trellis_snmp.yaml')
class D(yaml.SafeDumper):
    def ignore_aliases(self, data): return True
def str_presenter(dumper, data):
    if '\n' in data:
        return dumper.represent_scalar('tag:yaml.org,2002:str', data, style='|')
    return dumper.represent_scalar('tag:yaml.org,2002:str', data)
D.add_representer(str, str_presenter)
with open(out, 'w') as f:
    yaml.dump(doc, f, Dumper=D, sort_keys=False, allow_unicode=True, width=4096)
print('wrote', out)
