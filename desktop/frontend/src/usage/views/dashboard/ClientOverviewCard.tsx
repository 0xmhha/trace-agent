import { t } from '../../../i18n'
import { clientLabel, clientTone } from '../../clients'
import type { AgentClient, ClientUsage, Coverage } from '../../types'
import { Card, Empty, Pill, fmtCompact, fmtInt, fmtPct, ratio, sumTokens } from '../../ui'

export function ClientOverviewCard(p: {
  clients: readonly ClientUsage[]
  coverage: Coverage
  onSelect: (client: Exclude<AgentClient, 'auto'>) => void
}) {
  const { clients, coverage, onSelect } = p
  return (
    <Card
      title={t('dashboard.clientsTitle')}
      hint={t('dashboard.clientsHint')}
      className="u-span-12"
    >
      {clients.length === 0 ? (
        <Empty coverage={coverage} />
      ) : (
        <div className="u-table-wrap">
          <table className="u-table">
            <thead>
              <tr>
                <th scope="col">{t('dashboard.colClient')}</th>
                <th scope="col" className="num">{t('dashboard.colSessions')}</th>
                <th scope="col" className="num">{t('dashboard.colPrompts')}</th>
                <th scope="col" className="num">{t('dashboard.colTokens')}</th>
                <th scope="col" className="num">{t('dashboard.colToolCalls')}</th>
                <th scope="col" className="num">{t('dashboard.colErrors')}</th>
                <th scope="col" className="num">{t('dashboard.colPending')}</th>
              </tr>
            </thead>
            <tbody>
              {clients.map((row) => {
                const errRate = ratio(row.toolErrors, row.toolCalls)
                return (
                  <tr
                    key={row.client}
                    className="clickable"
                    onClick={() => {
                      if (row.client !== 'auto') onSelect(row.client)
                    }}
                  >
                    <th scope="row">
                      <Pill tone={clientTone(row.client)}>{clientLabel(row.client)}</Pill>
                    </th>
                    <td className="num">{fmtInt(row.sessions)}</td>
                    <td className="num">{fmtInt(row.prompts)}</td>
                    <td className="num">{fmtCompact(sumTokens(row.tokens))}</td>
                    <td className="num">{fmtInt(row.toolCalls)}</td>
                    <td className="num">
                      {row.toolErrors > 0 ? (
                        <Pill tone={errRate != null && errRate >= 0.15 ? 'bad' : 'warn'}>
                          {fmtInt(row.toolErrors)} ({fmtPct(errRate)})
                        </Pill>
                      ) : (
                        <span className="u-sess-zero">0</span>
                      )}
                    </td>
                    <td className="num">
                      {row.toolPending > 0 ? (
                        <Pill tone="warn">{fmtInt(row.toolPending)}</Pill>
                      ) : (
                        <span className="u-sess-zero">0</span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}
