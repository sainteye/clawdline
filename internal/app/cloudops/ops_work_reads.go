package cloudops

var workHooks = map[string]opHooks{
	"work.v2.image":       {shape: shapeImage},
	"project-unify-apply": {partial: stoppedUnify},
}
