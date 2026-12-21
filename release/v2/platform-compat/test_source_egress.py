import copy
import importlib.util
from pathlib import Path
import unittest

f=Path(__file__).with_name("preflight.py")
spec=importlib.util.spec_from_file_location("preflight",f)
p=importlib.util.module_from_spec(spec);spec.loader.exec_module(p)
class EgressContract(unittest.TestCase):
    def setUp(self):
        self.closed={"services":{"app":{"networks":{"private":None,"loopback_edge":None}},"pg":{"networks":{"private":None}},"worker1":{"network_mode":"none"}},"networks":{"private":{},"loopback_edge":{}}}
        self.open=copy.deepcopy(self.closed)
        self.open["services"]["app"]["networks"]={"private":{"gw_priority":-1},"loopback_edge":{"gw_priority":0},"source_egress":{"gw_priority":100}}
        self.open["networks"]["source_egress"]={"driver":"bridge","driver_opts":{"com.docker.network.bridge.enable_ip_masquerade":"true","com.docker.network.bridge.enable_icc":"false","com.docker.network.bridge.gateway_mode_ipv4":"nat"}}
    def test_defaults_and_explicit_activation(self):
        p.source_egress_contract(self.closed,False)
        p.source_egress_contract(self.open,True)
        with self.assertRaises(SystemExit):p.source_egress_contract(self.open,False)
    def test_guard_rejects_non_app_member(self):
        self.open['services']['pg']['networks']['source_egress']={}
        with self.assertRaisesRegex(SystemExit,'App-only'):p.source_egress_contract(self.open,True)
    def test_gateway_must_be_explicit(self):
        del self.open['services']['app']['networks']['source_egress']['gw_priority']
        with self.assertRaisesRegex(SystemExit,'gateway'):p.source_egress_contract(self.open,True)
    def test_refuse_proxy_ipv6_and_disabled_nat(self):
        for failure in ('proxy','ipv6','nat'):
            bad=copy.deepcopy(self.open)
            if failure=='proxy':bad['services']['app']['environment']={'HTTP_PROXY':'fixture.invalid'}
            if failure=='ipv6':bad['networks']['source_egress']['enable_ipv6']=True
            if failure=='nat':bad['networks']['source_egress']['driver_opts']['com.docker.network.bridge.enable_ip_masquerade']='false'
            with self.subTest(failure=failure),self.assertRaises(SystemExit):p.source_egress_contract(bad,True)
if __name__=='__main__':unittest.main(verbosity=2)
