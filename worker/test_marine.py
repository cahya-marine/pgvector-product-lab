import unittest
from marine import parse_product


class MarineParserTest(unittest.TestCase):
    def test_supplier_identity_specs_and_related_products(self):
        html = '''<script>Product number: 999999</script>
        <h1>Test &amp; Marine Pump</h1><p>Last updated: 01/12/2026</p>
        <b>Product number:</b><span>123456</span><p>Marine pump.</p>
        <nav>Product information</nav><nav>Specification</nav>
        <h2>Product information</h2><p>Stainless steel</p>
        <h2>Specification</h2><p>Capacity 45 ltr</p>
        <h2>Related products</h2><p>Product number:</p><p>888888</p>'''
        row = parse_product(html, 'https://www.wilhelmsen.com/product-catalogue/products/pumps/test/')
        self.assertEqual(row['asin'], 'WSS0123456')
        self.assertEqual(row['source_sku'], '123456')
        self.assertEqual(row['title'], 'Test & Marine Pump')
        self.assertIn('Capacity 45 ltr', row['description'])
        self.assertNotIn('888888', row['description'])
        self.assertIsNone(row['price'])

    def test_category_page_has_no_product(self):
        self.assertIsNone(parse_product('<h1>Pumps</h1>', 'unused'))

    def test_family_bundle_is_not_the_main_product(self):
        html = '<h1>Hose clamps</h1><h2>Product information</h2><p>This bundle contains:</p><p>Product number:</p><p>123456</p>'
        self.assertIsNone(parse_product(html, 'unused'))


if __name__ == '__main__':
    unittest.main()
