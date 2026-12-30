import { FormSection } from '@/components/form/FormSection'
import { useNodesT } from '../shared/useNodesT'
import { FieldRow, SelectField, SubHeading, SwitchField, TextField, dashed, type SectionProps } from './controls'
import { offered, shows, takesNetwork } from './coreSupport'
import { applyNetworkChange, applySecurityChange } from './formRules'
import { PROTOCOL_OPTIONS, TCP_HEADER_TYPES, VLESS_FLOWS, VLESS_NETWORKS, VLESS_SECURITIES, XHTTP_MODES, type VlessNetwork, type VlessSecurity } from './inboundModel'

/**
 * Network, security and flow of VLESS, VMess and Trojan (they ride on the same Xray transport layer; only
 * the inner protocol settings differ), then the fields of the chosen network. The options the panel or the
 * protocol cannot take are not offered rather than offered and refused later.
 */
export function TransportSection({ form, setForm, update, support }: SectionProps) {
  const t = useNodesT()
  const trojan = form.protocol === 'trojan'
  // A stored Trojan inbound of a Passwall Node may have no TLS: it is shown as it is, with the way to turn TLS on.
  const locked = trojan && (!support.core || form.vless_security === 'tls')
  const network = form.vless_network
  const proxyProtocol = t('nodes.create_dialog.accept_proxy_protocol')
  const proxy = (set: boolean) => shows(support, support.proxyProtocol, set)
  const header = shows(support, support.tcpHeader, !['', 'none'].includes(form.tcp_header_type))
  const protocolLabel = PROTOCOL_OPTIONS.find(o => o.value === form.protocol)?.label ?? form.protocol

  return (
    <FormSection title={t('nodes.inbound_form.section_transport')} description={protocolLabel}>
      <FieldRow className="sm:grid-cols-3">
        {/* xhttp is Xray's; sing-box has plain http instead. */}
        <SelectField label={t('nodes.create_dialog.vless_network')} value={network}
          hint={support.core && !takesNetwork(support, network) ? t('nodes.create_dialog.core_refuses', { core: support.core }) : undefined}
          options={support.core ? offered(VLESS_NETWORKS, support.networks, network) : VLESS_NETWORKS.filter(o => support.networks.includes(o.value))}
          onChange={v => setForm(prev => applyNetworkChange(prev, v as VlessNetwork, support))} />
        {/* Trojan must run over TLS, so its selector is locked: a config that would not start cannot be picked. REALITY is VLESS-only in
            practice (VMess clients never shipped it), so only VLESS is offered it. */}
        <SelectField label={t('nodes.create_dialog.vless_security')} value={locked ? 'tls' : form.vless_security} disabled={locked}
          options={VLESS_SECURITIES.filter(o => (!!support.core && o.value === form.vless_security) || !(o.value === 'reality' && form.protocol !== 'vless') && !(o.value === 'none' && trojan && !!support.core))}
          onChange={v => setForm(prev => applySecurityChange(prev, v as VlessSecurity, support))} />
        {form.protocol === 'vless' && (
          <SelectField label={t('nodes.create_dialog.vless_flow')} value={form.vless_flow} options={support.core ? offered(dashed(VLESS_FLOWS), support.flows, form.vless_flow) : dashed(VLESS_FLOWS)} onChange={v => setForm(prev => ({ ...prev, vless_flow: v, vless_flow_held: undefined }))} />
        )}
      </FieldRow>

      {network === 'tcp' && (header || proxy(form.tcp_accept_proxy_protocol)) && (
        <>
          <SubHeading>{t('nodes.create_dialog.section_tcp')}</SubHeading>
          <FieldRow>
            {header && <SelectField label={t('nodes.create_dialog.tcp_header_type')} value={form.tcp_header_type} options={dashed(TCP_HEADER_TYPES)} onChange={v => update('tcp_header_type', v)} />}
            {proxy(form.tcp_accept_proxy_protocol) && <SwitchField label={proxyProtocol} checked={form.tcp_accept_proxy_protocol} onChange={c => update('tcp_accept_proxy_protocol', c)} />}
          </FieldRow>
        </>
      )}

      {network === 'ws' && (
        <>
          <SubHeading>{t('nodes.create_dialog.section_ws')}</SubHeading>
          <FieldRow>
            <TextField label={t('nodes.create_dialog.ws_path')} value={form.ws_path} onChange={v => update('ws_path', v)} />
            <TextField label={t('nodes.create_dialog.ws_host')} value={form.ws_host} onChange={v => update('ws_host', v)} />
          </FieldRow>
          {proxy(form.ws_accept_proxy_protocol) && <SwitchField label={proxyProtocol} checked={form.ws_accept_proxy_protocol} onChange={c => update('ws_accept_proxy_protocol', c)} />}
        </>
      )}

      {network === 'grpc' && (
        <>
          <SubHeading>{t('nodes.create_dialog.section_grpc')}</SubHeading>
          <FieldRow>
            <TextField label={t('nodes.create_dialog.grpc_service_name')} value={form.grpc_service_name} onChange={v => update('grpc_service_name', v)} />
            {shows(support, support.grpcExtras, !!form.grpc_authority) && <TextField label={t('nodes.create_dialog.grpc_authority')} value={form.grpc_authority} onChange={v => update('grpc_authority', v)} />}
          </FieldRow>
          {shows(support, support.grpcExtras, form.grpc_multi_mode) && <SwitchField label={t('nodes.create_dialog.grpc_multi_mode')} checked={form.grpc_multi_mode} onChange={c => update('grpc_multi_mode', c)} />}
        </>
      )}

      {(network === 'httpupgrade' || network === 'http') && (
        <>
          <SubHeading>{network === 'http' ? 'HTTP' : t('nodes.create_dialog.section_httpupgrade')}</SubHeading>
          <FieldRow>
            <TextField label={t('nodes.create_dialog.ws_path')} value={form.httpupgrade_path} onChange={v => update('httpupgrade_path', v)} />
            <TextField label={t('nodes.create_dialog.ws_host')} value={form.httpupgrade_host} onChange={v => update('httpupgrade_host', v)} />
          </FieldRow>
          {network === 'httpupgrade' && proxy(form.httpupgrade_accept_proxy_protocol) && (
            <SwitchField label={proxyProtocol} checked={form.httpupgrade_accept_proxy_protocol} onChange={c => update('httpupgrade_accept_proxy_protocol', c)} />
          )}
        </>
      )}

      {network === 'xhttp' && (
        <>
          <SubHeading>{t('nodes.create_dialog.section_xhttp')}</SubHeading>
          <FieldRow className="sm:grid-cols-3">
            <TextField label={t('nodes.create_dialog.ws_path')} value={form.xhttp_path} onChange={v => update('xhttp_path', v)} />
            <TextField label={t('nodes.create_dialog.ws_host')} value={form.xhttp_host} onChange={v => update('xhttp_host', v)} />
            <SelectField label={t('nodes.create_dialog.xhttp_mode')} value={form.xhttp_mode} options={dashed(XHTTP_MODES)} onChange={v => update('xhttp_mode', v)} />
          </FieldRow>
        </>
      )}
    </FormSection>
  )
}
