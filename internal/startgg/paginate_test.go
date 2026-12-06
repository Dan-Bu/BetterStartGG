package startgg

import (
	"context"
	"errors"
	"testing"
)

func TestPerPage(t *testing.T) {
	cases := []struct{ cost, overhead, want int }{
		{5, 0, 200},
		{5, 10, 198},
		{1, 0, 500},
		{2000, 0, 1},
		{0, 0, 500},
	}
	for _, c := range cases {
		if got := PerPage(c.cost, c.overhead); got != c.want {
			t.Errorf("PerPage(%d,%d)=%d want %d", c.cost, c.overhead, got, c.want)
		}
	}
}

func TestPagesIteratesAll(t *testing.T) {
	data := [][]int{{1, 2}, {3, 4}, {5}}
	var pagesFetched []int
	got, err := All(context.Background(), func(_ context.Context, page int) ([]int, PageInfo, error) {
		pagesFetched = append(pagesFetched, page)
		return data[page-1], PageInfo{Total: 5, TotalPages: 3}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[4] != 5 {
		t.Fatalf("got %v", got)
	}
	if len(pagesFetched) != 3 {
		t.Fatalf("fetched %v", pagesFetched)
	}
}

func TestPagesStopsOnError(t *testing.T) {
	boom := errors.New("boom")
	got, err := All(context.Background(), func(_ context.Context, page int) ([]int, PageInfo, error) {
		if page == 2 {
			return nil, PageInfo{}, boom
		}
		return []int{1}, PageInfo{TotalPages: 5}, nil
	})
	if !errors.Is(err, boom) || len(got) != 1 {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestPagesEarlyBreak(t *testing.T) {
	calls := 0
	for n, err := range Pages(context.Background(), func(_ context.Context, page int) ([]int, PageInfo, error) {
		calls++
		return []int{page}, PageInfo{TotalPages: 10}, nil
	}) {
		if err != nil || n == 2 {
			break
		}
	}
	if calls != 2 {
		t.Fatalf("calls=%d want 2", calls)
	}
}
