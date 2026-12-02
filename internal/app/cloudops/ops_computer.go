package cloudops

func init() {
	register(
		op{name: "computer-approval"},
		op{name: "computer-audit", read: true},
		op{name: "computer-control"},
		op{name: "computer-person-input"},
		op{name: "computer-person-snapshot"},
		op{name: "computer-preview", read: true},
		op{name: "computer-resume"},
		op{name: "computer-settings-read", read: true},
		op{name: "computer-settings-write"},
		op{name: "computer-setup-install-driver"},
		op{name: "computer-setup-request-permission"},
		op{name: "computer-status", read: true},
		op{name: "computer-stop"},
	)
}
