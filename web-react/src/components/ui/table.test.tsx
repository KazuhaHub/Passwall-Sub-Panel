// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from './table'

afterEach(cleanup)

function Demo({ cellClass }: { cellClass?: string }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Status</TableHead>
          <TableHead>Name</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableRow>
          <TableCell className={cellClass}>pending</TableCell>
          <TableCell>example</TableCell>
        </TableRow>
      </TableBody>
    </Table>
  )
}

// A table usually sits flush inside a bordered card, where the row's own edge cells are the
// only thing between content and the border. At the 8px every cell has, a filled
// badge in the first column reads as touching it.
describe('table: edge cells keep content off the card border', () => {
  it('insets the first and last cell of header and body rows', () => {
    render(<Demo />)
    for (const text of ['Status', 'Name', 'pending', 'example']) {
      const cls = screen.getByText(text).className
      expect(cls).toContain('first:pl-4')
      expect(cls).toContain('last:pr-4')
    }
  })

  it('lets a cell that owns its width opt out of the inset', () => {
    render(<Demo cellClass="w-8 px-0 first:pl-0" />)
    const cls = screen.getByText('pending').className
    expect(cls).toContain('first:pl-0')
    expect(cls).not.toContain('first:pl-4')
  })
})
