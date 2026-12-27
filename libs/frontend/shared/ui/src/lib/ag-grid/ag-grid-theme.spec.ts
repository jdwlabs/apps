import { createGrid, GridApi } from 'ag-grid-community';
import { jdwGridTheme } from './ag-grid-theme';

describe('jdwGridTheme', () => {
  let host: HTMLElement;
  let api: GridApi;

  beforeEach(() => {
    host = document.createElement('div');
    document.body.appendChild(host);
    api = createGrid(host, {
      theme: jdwGridTheme,
      columnDefs: [{ field: 'name', filter: true }],
      rowData: [{ name: 'a' }, { name: 'b' }],
      pagination: true,
      rowSelection: { mode: 'multiRow', checkboxes: true },
    });
  });

  afterEach(() => {
    api.destroy();
    host.remove();
  });

  it('should give a grid that uses it paging', () => {
    expect(host.querySelector('.ag-paging-panel')).not.toBeNull();
  });

  it('should give a grid that uses it filters', async () => {
    await api.setColumnFilterModel('name', { type: 'equals', filter: 'a' });
    api.onFilterChanged();

    expect(api.getDisplayedRowCount()).toBe(1);
  });

  it('should give a grid that uses it row selection', () => {
    api.getDisplayedRowAtIndex(0)?.setSelected(true);

    expect(api.getSelectedRows()).toEqual([{ name: 'a' }]);
  });
});
