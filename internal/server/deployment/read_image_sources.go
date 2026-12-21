package deployment

import "aiseed.ai/aiseed/internal/server/store"

// WithTemplateImage preloads the detail's catalog facts and propagates read failures.
func (l StoreRows) WithTemplateImage(dep *store.Deployment) (StoreRows, error) {
	images, err := templateSpecImagesOf(l.st, []*store.Deployment{dep})
	if err != nil {
		return l, err
	}
	l.templateImages = images
	return l, nil
}

func (l StoreRows) TemplateSpecImage(dep *store.Deployment) (store.TemplateSpecImage, bool) {
	key, ok := TemplateSpecKeyOf(dep)
	if !ok {
		return store.TemplateSpecImage{}, false
	}
	if l.templateImages != nil {
		image, found := l.templateImages[key]
		return image, found
	}
	images, err := l.st.TemplateSpecImages([]store.TemplateSpecKey{key})
	if err != nil {
		return store.TemplateSpecImage{}, false
	}
	image, ok := images[key]
	return image, ok
}

func templateSpecImagesOf(st *store.Store, deployments []*store.Deployment) (map[store.TemplateSpecKey]store.TemplateSpecImage, error) {
	var keys []store.TemplateSpecKey
	for _, dep := range deployments {
		if key, ok := TemplateSpecKeyOf(dep); ok {
			keys = append(keys, key)
		}
	}
	return st.TemplateSpecImages(keys)
}

// TemplateSpecImage is the deployment's template spec's image as the list
// read it, or as its page read it again (Fresh).
func (l *ListRows) TemplateSpecImage(dep *store.Deployment) (store.TemplateSpecImage, bool) {
	key, ok := TemplateSpecKeyOf(dep)
	if !ok {
		return store.TemplateSpecImage{}, false
	}
	images := l.templateImages
	if l.fresh != nil && l.fresh.templateImages != nil && l.fresh.instances != nil {
		if _, onPage := l.fresh.instances[dep.ID]; onPage {
			images = l.fresh.templateImages
		}
	}
	image, ok := images[key]
	return image, ok
}
