package sortx

func permute(d Data, p []int32) error {
	for i := range p {
		j := i
		for int(p[j]) != i {
			next := int(p[j])
			if err := d.Swap(j, next); err != nil {
				return err
			}
			p[j] = int32(j)
			j = next
		}
		p[j] = int32(j)
	}
	return nil
}

func heapSort(d Data, n int) error {
	for root := n/2 - 1; root >= 0; root-- {
		if err := sift(d, root, n); err != nil {
			return err
		}
	}
	for end := n - 1; end > 0; end-- {
		if err := d.Swap(0, end); err != nil {
			return err
		}
		if err := sift(d, 0, end); err != nil {
			return err
		}
	}
	return nil
}

func sift(d Data, root, n int) error {
	j, depth := root, 0
	for ; j < n/2; depth++ {
		child := 2*j + 1
		if child+1 < n {
			lt, err := d.Less(child, child+1)
			if err != nil {
				return err
			}
			if lt {
				child++
			}
		}
		j = child
	}
	for ; depth > 0; depth-- {
		lt, err := d.Less(j, root)
		if err != nil {
			return err
		}
		if !lt {
			break
		}
		j = (j - 1) / 2
	}
	for ; depth > 0; depth-- {
		next := (j+1)>>(depth-1) - 1
		if err := d.Swap(root, next); err != nil {
			return err
		}
		root = next
	}
	return nil
}
