#!/usr/bin/env python3
"""Generates trellis_snmp.yaml, the Zabbix 7.0+ templates for TRELLIS-MIB.

Two templates in one file:
  Trellis mesh node by SNMP     one host per node: radios, links, clients, traps
  Trellis network by SNMP       one host per network: the node roster, watched
                                devices, and host prototypes that create the
                                node hosts above

UUIDs are derived from names so re-running keeps them stable (Zabbix
matches template entities by UUID on re-import). They carry v4 version
and variant bits because Zabbix's importer insists on that format.
"""
import uuid, yaml, sys, os

T = 'Trellis mesh node by SNMP'
N = 'Trellis network by SNMP'
NODE_GROUP = 'Trellis nodes'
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

# An empty table on the network template means the polled node has no
# current copy of the network view, not that the network has no nodes:
# fail the step so discovery keeps what it has instead of losing it all.
EMPTY_GUARD = {'type': 'JAVASCRIPT', 'parameters': [
    'if (JSON.parse(value).length === 0)\n'
    '    throw "Empty table: the polled node has no current copy of the network view (is the primary reachable?).";\n'
    'return value;']}

def lld(name, key, master, macros, protos, desc, lifetime=None, status=None, filt=None, guard=False, keep=False):
    params = []
    for m, oid, fmt in macros:
        params += [m, f'{B}.{oid}', fmt]
    r = {'uuid': uid('lld', key), 'name': name, 'type': 'DEPENDENT', 'key': key, 'delay': '0'}
    if status: r['status'] = status
    if filt: r['filter'] = filt
    if lifetime: r['lifetime'] = lifetime
    if keep: r['enabled_lifetime_type'] = 'DISABLE_NEVER'
    r['description'] = desc
    r['item_prototypes'] = protos
    r['master_item'] = {'key': master}
    r['preprocessing'] = [{'type': 'SNMP_WALK_TO_JSON', 'parameters': params}] + ([EMPTY_GUARD] if guard else []) + \
                         [{'type': 'DISCARD_UNCHANGED_HEARTBEAT', 'parameters': ['1h']}]
    return r

def ref(key, host=T):
    return f'/{host}/{key}'

# A signal of 0 dBm is "no reading" (a link or station that just appeared,
# a device that is not connected), never a real level.
NO_ZERO_SIGNAL = [{'type': 'IN_RANGE', 'parameters': ['-127', '-1'], 'error_handler': 'DISCARD_VALUE'}]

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
    snmp_get('Primary node', '1.1.8.0', 'trellis.primary.name', delay='5m', value_type='CHAR', pre=heartbeat()),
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
    snmp_get('Mesh routing algorithm', '1.1.16.0', 'trellis.mesh.routing', delay='5m', valuemap='TRELLIS-MIB::trellisMeshRouting',
             pre=heartbeat('12h'), component='wireless',
             desc='MIB: TRELLIS-MIB\nbatman-adv routing algorithm: BATMAN_IV routes by packet delivery (TQ), BATMAN_V by estimated throughput. Needs 0.10.0.'),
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
              'The primary reports that a node stopped reporting. Closed by the matching node-up notification. The "Node ... is offline" trigger of the Trellis network template covers the same condition; disable one of the two if you get both.',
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
    trap_trig('Trellis: Mesh routing switched (trap)', 'trellisRoutingChanged|4747[.]0[.]13[^0-9]', None, 'INFO',
              'Every node that was online now runs the new mesh routing algorithm (the trap text names it). Acknowledge to close.', 'network', 'routing'),
    trap_trig('Trellis: Mesh routing switched back (trap)', 'trellisRoutingRolledBack|4747[.]0[.]14[^0-9]', None, 'WARNING',
              'A switch of the mesh routing algorithm did not complete in time and the primary switched the network back. The trap text names the nodes that did not come back. Acknowledge to close.', 'network', 'routing'),
    trap_trig('Trellis: Firmware fell back on {NODE} (trap)', 'trellisFirmwareFallback|4747[.]0[.]12[^0-9]', None, 'HIGH',
              'New firmware did not come up on the node (it could not rejoin in time, or did not boot), and the node went back to its previous firmware. The trap text names both versions. Check the node\'s logs before trying that firmware again. Acknowledge to close.', 'node', name_tag),
]

# ------------------------------------------------------------------ tables

items += [
    walk_master('SNMP walk radios', 'trellis.radio.walk', '1.2.1', 'MIB: TRELLIS-MIB\nWalk of trellisRadioTable, used by radio discovery.'),
    walk_master('SNMP walk mesh links', 'trellis.link.walk', '1.3.1', 'MIB: TRELLIS-MIB\nWalk of trellisLinkTable, used by mesh link discovery.'),
    walk_master('SNMP walk clients', 'trellis.client.walk', '1.4.1', 'MIB: TRELLIS-MIB\nWalk of trellisClientTable, used by client discovery.'),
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
# Whether this node routes over the link; nodes before 0.10.2 do not say,
# and their links count as routed, as before.
# TruthValue: 1 true, 2 false. Judged over 5 minutes: a route touches a weak
# link for a second now and then when batman-adv misses announcements from
# the best next hop. Every poll is kept (no heartbeat), or there would be
# no values to judge.
ROUTED = f'max({ref("trellis.link.routed[{#SNMPINDEX}]")},5m)=1'
UNROUTED = f'min({ref("trellis.link.routed[{#SNMPINDEX}]")},5m)=2'
routed_item = proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Carries routes', 'trellis.link.routed[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.13',
                    valuemap='SNMPv2-TC::TruthValue', component='wireless', extra_tags={'peer': '{#PEERNAME}'},
                    desc='MIB: TRELLIS-MIB\nWhether any of this node\'s best routes go through the neighbour. Link alerts apply only while it does. Treated as true on nodes that do not report it.')
routed_item['preprocessing'][0].update({'error_handler': 'CUSTOM_VALUE', 'error_handler_params': '1'})

link = lld('Mesh link discovery', 'trellis.link.discovery', 'trellis.link.walk',
    [('{#PEERMAC}', '1.3.1.2', '2'), ('{#PEERNAME}', '1.3.1.3', '0'), ('{#PEERID}', '1.3.1.4', '0')],
    [
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Quality', 'trellis.link.tq[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.5', value_type='FLOAT', units='%',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['0.392156863']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'},
              desc='batman-adv transmit quality towards the neighbour, as a percentage of 255.',
              triggers=[
                  {'uuid': uid('tproto', 'link-tq'), 'expression': f'max({ref("trellis.link.tq[{#SNMPINDEX}]")},5m)*2.55<{TQ_MIN} and {ROUTED}',
                   'recovery_mode': 'RECOVERY_EXPRESSION',
                   'recovery_expression': f'min({ref("trellis.link.tq[{#SNMPINDEX}]")},5m)*2.55>={TQ_MIN}+10 or {UNROUTED}',
                   'name': 'Trellis: Mesh link to {#PEERNAME} is degraded',
                   'event_name': 'Trellis: Mesh link to {#PEERNAME} is degraded (quality below ' + TQ_MIN + '/255 for 5m)',
                   'opdata': 'Quality: {ITEM.LASTVALUE1}', 'priority': 'WARNING',
                   'description': 'Packet loss on the mesh hop is high. Move the nodes closer or remove obstacles. Only while this node has routed over the link for 5 minutes. Recovers once quality stays 10/255 above the threshold for 5 minutes (so a link sitting on the threshold does not flap) or no route has used the link for 5 minutes. BATMAN_IV only.',
                   'tags': tags(scope='performance')},
                  {'uuid': uid('tproto', 'link-lost'), 'expression': f'nodata({ref("trellis.link.lastseen[{#SNMPINDEX}]")},5m)=1',
                   'name': 'Trellis: Mesh link to {#PEERNAME} lost', 'priority': 'AVERAGE', 'manual_close': 'YES',
                   'description': 'The neighbour has not been seen on the mesh for 5 minutes. Close manually if the node was moved or removed on purpose.',
                   'tags': tags(scope='availability')},
              ]),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Signal', 'trellis.link.signal[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.6', value_type='FLOAT', units='dBm',
              component='wireless', extra_tags={'peer': '{#PEERNAME}'}, pre_extra=NO_ZERO_SIGNAL,
              desc='MIB: TRELLIS-MIB\nSignal of the neighbour as this node hears it. Readings of 0 (no data yet) are discarded.',
              triggers=[{'uuid': uid('tproto', 'link-signal'), 'expression': f'max({ref("trellis.link.signal[{#SNMPINDEX}]")},5m)<{{$TRELLIS.MESH.SIGNAL.MIN}} and {ROUTED}',
                         'recovery_mode': 'RECOVERY_EXPRESSION',
                         'recovery_expression': f'min({ref("trellis.link.signal[{#SNMPINDEX}]")},5m)>={{$TRELLIS.MESH.SIGNAL.MIN}}+3 or {UNROUTED}',
                         'description': 'Only while this node has routed over the link for 5 minutes: a weak link the mesh routes around hurts nobody. Recovers once the signal stays 3 dB above the threshold for 5 minutes (so a link sitting on the threshold does not flap) or no route has used the link for 5 minutes.',
                         'name': 'Trellis: Mesh link to {#PEERNAME} has weak signal',
                         'event_name': 'Trellis: Mesh link to {#PEERNAME} has weak signal (below {$TRELLIS.MESH.SIGNAL.MIN} dBm for 5m)',
                         'opdata': 'Signal: {ITEM.LASTVALUE1}', 'priority': 'INFO', 'tags': tags(scope='performance')}]),
        routed_item,
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): TX rate', 'trellis.link.txrate[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.7', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'}),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): RX rate', 'trellis.link.rxrate[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.8', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'}),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Estimated throughput', 'trellis.link.throughput[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.12', units='bps',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['1000']}], component='wireless', extra_tags={'peer': '{#PEERNAME}'},
              desc='MIB: TRELLIS-MIB\nBATMAN_V\'s estimate of the link, its routing metric. No values under BATMAN_IV.'),
        proto('link', 'Mesh link {#PEERNAME} ({#PEERMAC}): Last seen', 'trellis.link.lastseen[{#SNMPINDEX}]', 'trellis.link.walk', '1.3.1.9', units='s',
              pre_extra=[{'type': 'MULTIPLIER', 'parameters': ['0.001']}], value_type='FLOAT', component='wireless', extra_tags={'peer': '{#PEERNAME}'},
              desc='MIB: TRELLIS-MIB\nTime since batman-adv last heard the neighbour. Present under both routing algorithms; "link lost" watches it.'),
    ],
    'Direct mesh neighbours of this node, by MAC.', lifetime='7d')

CLIENT_MACROS = [('{#MAC}', '1.4.1.2', '2'), ('{#SSID}', '1.4.1.4', '0'), ('{#IP}', '1.4.1.12', '0'), ('{#HOSTNAME}', '1.4.1.13', '0'),
                 ('{#CONN}', '1.4.1.14', '0'), ('{#PORT}', '1.4.1.3', '0')]
def conn_filter(v):
    return {'evaltype': 'AND', 'conditions': [{'macro': '{#CONN}', 'value': f'^{v}$', 'formulaid': 'A'}]}

client = lld('Client discovery', 'trellis.client.discovery', 'trellis.client.walk', CLIENT_MACROS,
    [
        proto('client', 'Client {#MAC} {#HOSTNAME}: Signal', 'trellis.client.signal[{#SNMPINDEX}]', 'trellis.client.walk', '1.4.1.6', value_type='FLOAT', units='dBm', component='client', extra_tags={'client': '{#MAC}'},
              pre_extra=NO_ZERO_SIGNAL),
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

def gitem(key, i=0, side=None, drawtype=None, host=T):
    g = {'color': COLORS[i % len(COLORS)], 'item': {'host': host, 'key': key}}
    if i: g = {'sortorder': str(i), **g}
    if drawtype: g['drawtype'] = drawtype
    if side: g['yaxisside'] = side
    return g

def graph(kind, name, keys, ymin0=False, ymax100=False, sides=None, gtype=None, host=T):
    g = {'uuid': uid(kind, name), 'name': name}
    if gtype: g['type'] = gtype
    if ymin0: g['ymin_type_1'] = 'FIXED'
    if ymax100: g['ymax_type_1'] = 'FIXED'
    g['graph_items'] = [gitem(k, i, side=(sides or {}).get(k), drawtype='BOLD_LINE', host=host) for i, k in enumerate(keys)]
    return g

radio['graph_prototypes'] = [
    graph('gproto', 'Radio {#IFNAME} ({#SSID}): Clients', ['trellis.radio.clients[{#IFNAME}]'], ymin0=True),
    graph('gproto', 'Radio {#IFNAME} ({#SSID}): Airtime', ['trellis.radio.busy[{#IFNAME}]', 'trellis.radio.busy.other[{#IFNAME}]'], ymin0=True, ymax100=True),
]
link['graph_prototypes'] = [
    graph('gproto', 'Mesh link {#PEERNAME} ({#PEERMAC}): Quality and signal',
          ['trellis.link.tq[{#SNMPINDEX}]', 'trellis.link.signal[{#SNMPINDEX}]'], sides={'trellis.link.signal[{#SNMPINDEX}]': 'RIGHT'},
          ymin0=True, ymax100=True),
    graph('gproto', 'Mesh link {#PEERNAME} ({#PEERMAC}): PHY rate',
          ['trellis.link.txrate[{#SNMPINDEX}]', 'trellis.link.rxrate[{#SNMPINDEX}]', 'trellis.link.throughput[{#SNMPINDEX}]'], ymin0=True),
]

graphs = [
    graph('graph', 'Trellis: Clients', ['trellis.clients', 'trellis.clients.wired'], ymin0=True),
    graph('graph', 'Trellis: CPU busy', ['trellis.cpu'], ymin0=True, ymax100=True),
    graph('graph', 'Trellis: Mesh neighbours', ['trellis.mesh.neighbors'], ymin0=True),
]

# ------------------------------------------------------------------ dashboard
# Widgets on a 72-column grid. Only widget types Zabbix allows on template
# dashboards: item value, graph (classic) and graph prototype.

_refs = iter(f'TR{i:03d}' for i in range(1000))

def w_item(key, x, y, w=12, h=3, host=T):
    return {'type': 'item', 'x': str(x), 'y': str(y), 'width': str(w), 'height': str(h), 'fields': [
        {'type': 'ITEM', 'name': 'itemid.0', 'value': {'host': host, 'key': key}},
        {'type': 'STRING', 'name': 'reference', 'value': next(_refs)},
    ]}

def w_graph(name, x, y, w=24, h=5, host=T):
    return {'type': 'graph', 'x': str(x), 'y': str(y), 'width': str(w), 'height': str(h), 'fields': [
        {'type': 'GRAPH', 'name': 'graphid.0', 'value': {'host': host, 'name': name}},
        {'type': 'STRING', 'name': 'reference', 'value': next(_refs)},
    ]}

def w_proto(name, x, y, w=72, h=5, columns=2, rows=1, host=T):
    f = [{'type': 'GRAPH_PROTOTYPE', 'name': 'graphid.0', 'value': {'host': host, 'name': name}}]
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
    ]}

template = {
    'uuid': uid('template', T), 'template': T, 'name': T,
    'description': (
        'Trellis mesh Wi-Fi node (https://github.com/jad3675/Linksys-LN1301-Trellis).\n\n'
        'MIBs used: TRELLIS-MIB (on the node at /TRELLIS-MIB.txt in the admin UI, or mibs/ in the repository).\n\n'
        'Normally not linked by hand: "Trellis network by SNMP" creates one host per node with this template. '
        'It can also be linked to a host per node, polled at the node\'s own address. The current primary '
        'sends notifications (Trellis notifications item); configure snmptrapd as shown in the Trellis SNMP settings.'),
    'vendor': {'name': 'Trellis', 'version': '7.0-5'},
    'groups': [{'name': 'Templates/Network devices'}],
    'items': items,
    'discovery_rules': [radio, link, client, wired],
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
        {'uuid': uid('vm', 'routing'), 'name': 'TRELLIS-MIB::trellisMeshRouting', 'mappings': [{'value': '0', 'newvalue': 'unknown'}, {'value': '1', 'newvalue': 'BATMAN_IV'}, {'value': '2', 'newvalue': 'BATMAN_V'}]},
        {'uuid': uid('vm', 'oper'), 'name': 'TRELLIS-MIB::trellisRadioOperStatus', 'mappings': [{'value': '1', 'newvalue': 'up'}, {'value': '2', 'newvalue': 'down'}]},
    ],
}

# ================================================================== network
# One host per network, polled at any node (the primary is the natural
# choice; every node serves the same tables). It keeps the roster, the
# watched devices, and creates a host per node from host prototypes.

def net_get(name, oid, key, **kw):
    it = snmp_get(name, oid, key, **kw)
    it['uuid'] = uid('net-item', key)
    for t in it.get('triggers', []): t['uuid'] = uid('net-trigger', t['name'])
    return it

def net_walk(name, key, oid, desc):
    it = walk_master(name, key, oid, desc)
    it['uuid'] = uid('net-item', key)
    return it

ROSTER = [('{#ID}', '1.5.1.2', '0'), ('{#ROLE}', '1.5.1.4', '0'), ('{#ONLINE}', '1.5.1.5', '0'),
          ('{#APPLIED}', '1.5.1.7', '0'), ('{#FW}', '1.5.1.10', '0')]

def roster_item(name, key, js, value_type=None, desc=None, triggers=None):
    """A value computed from the whole roster (the cluster table walk)."""
    params = []
    for m, oid, fmt in ROSTER:
        params += [m, f'{B}.{oid}', fmt]
    it = {'uuid': uid('net-item', key), 'name': name, 'type': 'DEPENDENT', 'key': key, 'delay': '0'}
    if value_type: it['value_type'] = value_type
    if value_type in ('CHAR', 'TEXT'): it['trends'] = '0'
    if desc: it['description'] = desc
    it['preprocessing'] = [{'type': 'SNMP_WALK_TO_JSON', 'parameters': params},
                           {'type': 'JAVASCRIPT', 'parameters': [
                               'var rows = JSON.parse(value);\n'
                               'if (rows.length === 0)\n'
                               '    throw "Empty table: the polled node has no current copy of the network view.";\n' + js]}]
    it['master_item'] = {'key': 'trellis.cluster.walk'}
    it['tags'] = tags(component='cluster')
    if triggers: it['triggers'] = triggers
    return it

PRIMARY_ROW = ('var p = rows.filter(function (r) { return r["{#ROLE}"] == 3; });\n'
               'if (p.length !== 1)\n'
               '    throw "No primary in the roster.";\n')

net_items = [
    net_get('Network name', '1.1.5.0', 'trellis.net.name', delay='1h', value_type='CHAR', pre=heartbeat()),
    net_get('Primary node', '1.1.8.0', 'trellis.net.primary', delay='5m', value_type='CHAR', pre=heartbeat(),
            triggers=[trig('Trellis network: Primary node has changed',
                           f'last({ref("trellis.net.primary", N)},#1)<>last({ref("trellis.net.primary", N)},#2) and length(last({ref("trellis.net.primary", N)}))>0',
                           'INFO', event_name='Trellis network: Primary node has changed (now: {ITEM.VALUE})', manual=True, scope='notice',
                           desc='Someone promoted another node. Acknowledge to close.')]),
    net_walk('SNMP walk cluster nodes', 'trellis.cluster.walk', '1.5.1',
             'MIB: TRELLIS-MIB\nWalk of trellisClusterNodeTable, used by node discovery and the roster items.'),
    net_walk('SNMP walk devices', 'trellis.device.walk', '1.7.1',
             'MIB: TRELLIS-MIB\nWalk of trellisDeviceTable, used by watched device discovery.'),
    roster_item('Nodes', 'trellis.net.nodes', 'return rows.length;',
                desc='Nodes in the network.',
                triggers=[trig('Trellis network: No current network view from the polled node',
                               f'nodata({ref("trellis.net.nodes", N)},10m)=1', 'WARNING',
                               desc='The node this host polls has served no node table for 10 minutes. A member serves a copy it fetches from '
                                    'the primary, so it cannot reach the primary, or this host polls a node that is down. '
                                    'Point the host\'s interface at another node, preferably the primary.')]),
    roster_item('Nodes online', 'trellis.net.nodes.online',
                'return rows.filter(function (r) { return r["{#ONLINE}"] == 1; }).length;',
                desc='Nodes that reported to the primary in the last three minutes.'),
    roster_item('Primary firmware', 'trellis.net.firmware', PRIMARY_ROW + 'return p[0]["{#FW}"];', value_type='CHAR',
                desc='Trellis version on the primary; the other nodes are compared with it.'),
    roster_item('Configuration version', 'trellis.net.config.version', PRIMARY_ROW + 'return p[0]["{#APPLIED}"];',
                desc='Configuration version the primary runs; the other nodes are compared with it.'),
]
for it in net_items:
    if it['key'] in ('trellis.net.firmware', 'trellis.net.config.version'):
        it['preprocessing'].append({'type': 'DISCARD_UNCHANGED_HEARTBEAT', 'parameters': ['1h']})

NODE_MACROS = [('{#NODEID}', '1.5.1.2', '0'), ('{#NODENAME}', '1.5.1.3', '0'), ('{#NODEADDR}', '1.5.1.8', '0')]

def nref(key):
    return ref(key, N)

nodes = lld('Node discovery', 'trellis.cluster.discovery', 'trellis.cluster.walk', NODE_MACROS,
    [
        proto('cluster', 'Node {#NODENAME}: Online', 'trellis.cluster.online[{#NODEID}]', 'trellis.cluster.walk', '1.5.1.5', valuemap='SNMPv2-TC::TruthValue',
              component='cluster', extra_tags={'node': '{#NODENAME}'},
              triggers=[{'uuid': uid('tproto', 'node-offline'), 'expression': f'min({nref("trellis.cluster.online[{#NODEID}]")},3m)=2',
                         'name': 'Trellis network: Node {#NODENAME} is offline', 'priority': 'HIGH',
                         'description': 'The node has not reported to the primary for 3 minutes. The "Node is down" trap on the primary\'s node host covers the same condition; disable one of the two if you get both.',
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
    'Every node of the network, as the primary sees it.', lifetime='7d', guard=True, keep=True)

nodes['trigger_prototypes'] = [{
    'uuid': uid('tproto', 'node-firmware'),
    'expression': f'last({nref("trellis.cluster.firmware[{#NODEID}]")})<>last({nref("trellis.net.firmware")}) and length(last({nref("trellis.cluster.firmware[{#NODEID}]")}))>0',
    'name': 'Trellis network: Node {#NODENAME} runs different firmware than the primary',
    'opdata': 'Node: {ITEM.LASTVALUE1}, primary: {ITEM.LASTVALUE2}',
    'priority': 'INFO',
    'description': 'Expected during a rollout. If it persists, finish the upgrade from the Firmware page.',
    'tags': tags(scope='notice'),
}, {
    'uuid': uid('tproto', 'node-behind'),
    'expression': f'min({nref("trellis.cluster.version[{#NODEID}]")},15m)<last({nref("trellis.net.config.version")}) and last({nref("trellis.cluster.online[{#NODEID}]")})=1',
    'name': 'Trellis network: Node {#NODENAME} is behind on configuration',
    'opdata': 'Node: {ITEM.LASTVALUE1}, network: {ITEM.LASTVALUE2}',
    'priority': 'WARNING',
    'description': 'The node is online but has not applied the current configuration for 15 minutes. Check its apply error in the Trellis UI.',
    'tags': tags(scope='notice'),
}]
nodes['graph_prototypes'] = [
    graph('gproto', 'Node {#NODENAME}: Clients', ['trellis.cluster.clients[{#NODEID}]'], ymin0=True, host=N),
    graph('gproto', 'Node {#NODENAME}: Time since last report', ['trellis.cluster.lastseen[{#NODEID}]'], ymin0=True, host=N),
]

# Host prototypes live in a rule of their own, limited to rows with an
# address: a node the primary has no report for yet (just restarted) still
# gets its status items above, but no host with an empty interface. A host
# whose address drops out briefly is kept and stays enabled.
hosts = lld('Node host discovery', 'trellis.cluster.hosts', 'trellis.cluster.walk', NODE_MACROS, [],
    'Creates a host per node, with the "' + T + '" template and an SNMPv3 interface at the node\'s address. '
    'The credentials come from the global macros {$TRELLIS.SNMP.SECURITYNAME}, {$TRELLIS.SNMP.AUTHPASSPHRASE} and '
    '{$TRELLIS.SNMP.PRIVPASSPHRASE}: discovered hosts do not inherit this host\'s macros.',
    lifetime='30d', guard=True, keep=True,
    filt={'evaltype': 'AND', 'conditions': [{'macro': '{#NODEADDR}', 'value': '^[0-9]{1,3}([.][0-9]{1,3}){3}$', 'formulaid': 'A'}]})
del hosts['item_prototypes']
hosts['host_prototypes'] = [{
    'uuid': uid('hproto', 'node'),
    'host': 'trellis-{#NODEID}',
    'name': 'Trellis {#NODENAME}',
    'group_links': [{'group': {'name': NODE_GROUP}}],
    'templates': [{'name': T}],
    'tags': [{'tag': 'trellis-node', 'value': '{#NODENAME}'}],
    'custom_interfaces': 'YES',
    'interfaces': [{
        'type': 'SNMP', 'ip': '{#NODEADDR}', 'port': '161',
        'details': {
            'version': 'SNMPV3',
            'securityname': '{$TRELLIS.SNMP.SECURITYNAME}',
            'securitylevel': 'AUTHPRIV',
            'authprotocol': 'SHA256',
            'authpassphrase': '{$TRELLIS.SNMP.AUTHPASSPHRASE}',
            'privprotocol': 'AES128',
            'privpassphrase': '{$TRELLIS.SNMP.PRIVPASSPHRASE}',
        },
    }],
}]

# Watched devices: only those whose name or MAC matches the macros get items,
# so a phone gets a handful of items on one host, not a host of its own.
def dref(key):
    return nref(key + '[{#SNMPINDEX}]')
W = '"{#DEVNAME}"'
watched = lld('Watched device discovery', 'trellis.device.discovery', 'trellis.device.walk',
    [('{#DEVMAC}', '1.7.1.2', '2'), ('{#DEVNAME}', '1.7.1.3', '0')],
    [
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Connected', 'trellis.device.connected[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.4',
              valuemap='SNMPv2-TC::TruthValue', component='device', extra_tags={'device': '{#DEVNAME}'}),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Node', 'trellis.device.node[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.5', value_type='CHAR',
              component='device', extra_tags={'device': '{#DEVNAME}'}, pre_extra=heartbeat('12h'),
              desc='The node it is on, or was last on.'),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Signal', 'trellis.device.signal[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.6', value_type='FLOAT', units='dBm',
              component='device', extra_tags={'device': '{#DEVNAME}'}, pre_extra=NO_ZERO_SIGNAL,
              desc='Signal as its node hears it. No values while it is not connected.'),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Drops in the last hour', 'trellis.device.drops.hour[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.7',
              component='device', extra_tags={'device': '{#DEVNAME}'},
              desc='Times it dropped off and came back within two minutes.'),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Drops in the last 24 hours', 'trellis.device.drops.day[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.8',
              component='device', extra_tags={'device': '{#DEVNAME}'}),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Roams in the last 24 hours', 'trellis.device.roams[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.9',
              component='device', extra_tags={'device': '{#DEVNAME}'}),
        proto('device', 'Device {#DEVNAME} ({#DEVMAC}): Time since last seen', 'trellis.device.lastseen[{#SNMPINDEX}]', 'trellis.device.walk', '1.7.1.10', units='s',
              component='device', extra_tags={'device': '{#DEVNAME}'}, desc='0 while connected.'),
    ],
    'Devices from the network\'s two-week history whose name matches {$TRELLIS.WATCH.NAMES} or whose MAC matches {$TRELLIS.WATCH.MACS}. '
    'Both match nothing by default. Thresholds can be set per device with context macros, e.g. {$TRELLIS.WATCH.MISSING.MAX:"doorbell"}.',
    lifetime='7d', guard=True,
    filt={'evaltype': 'OR', 'conditions': [
        {'macro': '{#DEVNAME}', 'value': '{$TRELLIS.WATCH.NAMES}', 'formulaid': 'A'},
        {'macro': '{#DEVMAC}', 'value': '{$TRELLIS.WATCH.MACS}', 'formulaid': 'B'},
    ]})
watched['trigger_prototypes'] = [{
    'uuid': uid('tproto', 'device-missing'),
    'expression': f'last({dref("trellis.device.lastseen")})>{{$TRELLIS.WATCH.MISSING.MAX:{W}}}',
    'name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) has gone missing',
    'event_name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) has gone missing (not seen for {ITEM.LASTVALUE1})',
    'priority': 'WARNING',
    'description': 'Not connected to any node for longer than {$TRELLIS.WATCH.MISSING.MAX}. Last seen on the node in the "Node" item.',
    'tags': tags(scope='availability'),
}, {
    'uuid': uid('tproto', 'device-weak'),
    'expression': f'max({dref("trellis.device.signal")},15m)<{{$TRELLIS.WATCH.SIGNAL.MIN:{W}}} and last({dref("trellis.device.connected")})=1',
    'name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) has weak signal',
    'event_name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) has weak signal (below {$TRELLIS.WATCH.SIGNAL.MIN:' + W + '} dBm for 15m)',
    'opdata': 'Signal: {ITEM.LASTVALUE1}',
    'priority': 'INFO',
    'description': 'The device has stayed below the signal threshold for 15 minutes. A node closer to it, or moving it, helps.',
    'tags': tags(scope='performance'),
}, {
    'uuid': uid('tproto', 'device-drops'),
    'expression': f'last({dref("trellis.device.drops.hour")})>={{$TRELLIS.WATCH.DROPS.MAX:{W}}}',
    'recovery_mode': 'RECOVERY_EXPRESSION',
    'recovery_expression': f'last({dref("trellis.device.drops.hour")})=0',
    'name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) keeps dropping off',
    'event_name': 'Trellis network: Watched device {#DEVNAME} ({#DEVMAC}) keeps dropping off ({ITEM.LASTVALUE1} drops in the last hour)',
    'priority': 'WARNING',
    'description': 'The device dropped off and came back at least {$TRELLIS.WATCH.DROPS.MAX} times within an hour. '
                   'Closes after an hour without drops. Devices page in the Trellis UI shows where and when.',
    'tags': tags(scope='availability'),
}]
watched['graph_prototypes'] = [
    graph('gproto', 'Device {#DEVNAME} ({#DEVMAC}): Signal', ['trellis.device.signal[{#SNMPINDEX}]'], host=N),
    graph('gproto', 'Device {#DEVNAME} ({#DEVMAC}): Drops', ['trellis.device.drops.hour[{#SNMPINDEX}]', 'trellis.device.drops.day[{#SNMPINDEX}]'], ymin0=True, host=N),
]

net_graphs = [graph('graph', 'Trellis network: Nodes', ['trellis.net.nodes', 'trellis.net.nodes.online'], ymin0=True, host=N)]

net_dashboard = {'uuid': uid('dashboard', 'Trellis network'), 'name': 'Trellis network', 'pages': [
    page('Overview', [
        w_item('trellis.net.nodes', 0, 0, host=N), w_item('trellis.net.nodes.online', 12, 0, host=N),
        w_item('trellis.net.primary', 24, 0, host=N), w_item('trellis.net.firmware', 36, 0, host=N),
        w_item('trellis.net.config.version', 48, 0, host=N), w_item('trellis.net.name', 60, 0, host=N),
        w_graph('Trellis network: Nodes', 0, 3, w=72, host=N),
        w_proto('Node {#NODENAME}: Clients', 0, 8, h=10, columns=3, rows=2, host=N),
        w_proto('Node {#NODENAME}: Time since last report', 0, 18, h=10, columns=3, rows=2, host=N),
    ]),
    page('Watched devices', [
        w_proto('Device {#DEVNAME} ({#DEVMAC}): Signal', 0, 0, h=10, columns=3, rows=2, host=N),
        w_proto('Device {#DEVNAME} ({#DEVMAC}): Drops', 0, 10, h=10, columns=3, rows=2, host=N),
    ]),
]}

network = {
    'uuid': uid('template', N), 'template': N, 'name': N,
    'description': (
        'Trellis mesh Wi-Fi network (https://github.com/jad3675/Linksys-LN1301-Trellis).\n\n'
        'MIBs used: TRELLIS-MIB.\n\n'
        'Link to ONE host per network, with an SNMP interface at any node (preferably the primary; every node '
        'serves the network tables, members from a copy they fetch from the primary). It discovers the nodes and '
        'creates a host for each in the "' + NODE_GROUP + '" group with the "' + T + '" template. Set the SNMPv3 '
        'credentials as global macros {$TRELLIS.SNMP.SECURITYNAME}, {$TRELLIS.SNMP.AUTHPASSPHRASE} and '
        '{$TRELLIS.SNMP.PRIVPASSPHRASE} (Administration > Macros): discovered hosts do not inherit host macros.\n\n'
        'To follow particular devices, set {$TRELLIS.WATCH.NAMES} and/or {$TRELLIS.WATCH.MACS} on the host.'),
    'vendor': {'name': 'Trellis', 'version': '7.0-5'},
    'groups': [{'name': 'Templates/Network devices'}],
    'items': net_items,
    'discovery_rules': [nodes, hosts, watched],
    'tags': tags(**{'class': 'network'}) + [{'tag': 'target', 'value': 'trellis'}],
    'macros': [
        {'macro': '{$TRELLIS.WATCH.DROPS.MAX}', 'value': '3', 'description': 'Drops within an hour at which a watched device raises a problem. Per device: {$TRELLIS.WATCH.DROPS.MAX:"<name>"}.'},
        {'macro': '{$TRELLIS.WATCH.MACS}', 'value': '^CHANGE_IF_NEEDED$', 'description': 'Regular expression for the MACs of devices to watch, lower case with colons, e.g. ^(aa:bb:cc:dd:ee:ff|11:22:33:44:55:66)$'},
        {'macro': '{$TRELLIS.WATCH.MISSING.MAX}', 'value': '30m', 'description': 'How long a watched device may be away before it counts as missing. Per device: {$TRELLIS.WATCH.MISSING.MAX:"<name>"}.'},
        {'macro': '{$TRELLIS.WATCH.NAMES}', 'value': '^CHANGE_IF_NEEDED$', 'description': 'Regular expression for the host names of devices to watch, e.g. ^(doorbell|thermostat)$'},
        {'macro': '{$TRELLIS.WATCH.SIGNAL.MIN}', 'value': '-75', 'description': 'Signal in dBm a watched device should stay above. Per device: {$TRELLIS.WATCH.SIGNAL.MIN:"<name>"}.'},
    ],
    'dashboards': [net_dashboard],
    'valuemaps': [
        {'uuid': uid('net-vm', 'truth'), 'name': 'SNMPv2-TC::TruthValue', 'mappings': [{'value': '1', 'newvalue': 'true'}, {'value': '2', 'newvalue': 'false'}]},
    ],
}

# The network template's entities get UUIDs of their own. Some of them
# (node discovery and its prototypes) used to live on the node template;
# reusing their UUIDs would make an import try to move them between
# templates instead of creating them here.
def renamespace(o):
    if isinstance(o, dict):
        for k, v in o.items():
            if k == 'uuid': o[k] = uid('network-template', v)
            else: renamespace(v)
    elif isinstance(o, list):
        for v in o: renamespace(v)
renamespace(network)
renamespace(net_graphs)

doc = {'zabbix_export': {
    'version': '7.0',
    'template_groups': [{'uuid': uid('group', 'Templates/Network devices'), 'name': 'Templates/Network devices'}],
    'host_groups': [{'uuid': uid('hostgroup', NODE_GROUP), 'name': NODE_GROUP}],
    'templates': [template, network],
    'triggers': [
        trig('Trellis: Lost contact with the primary',
             f'min({ref("trellis.primary.contact.age")},5m)>{{$TRELLIS.PRIMARY.CONTACT.MAX}} and last({ref("trellis.node.role")})=2',
             'HIGH', opdata='Last contact: {ITEM.LASTVALUE1} ago',
             desc='This member cannot reach the primary. It keeps serving clients with its current configuration, but changes no longer reach it. If the primary is gone for good, promote a member.'),
    ],
    'graphs': graphs + net_graphs,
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
