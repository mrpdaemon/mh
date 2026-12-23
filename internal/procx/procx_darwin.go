package procx

func get(pid int) (Proc, error) { return psGet(pid) }
